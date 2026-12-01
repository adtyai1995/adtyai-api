package service

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"gorm.io/gorm"
)

type AdtyNotificationInput struct {
	Title           string   `json:"title"`
	Content         string   `json:"content"`
	ContentFormat   string   `json:"content_format"`
	Kind            string   `json:"kind"`
	Audience        string   `json:"audience"`
	TargetAudiences []string `json:"target_audiences"`
	TargetSiteIDs   []int    `json:"target_site_ids"`
	TargetSiteId    int      `json:"target_site_id"`
	TargetTeamId    int64    `json:"target_team_id"`
	TargetUserId    int      `json:"target_user_id"`
	Business        string   `json:"business"`
	Revision        int64    `json:"revision"`
	// SyncTelegram 勾了才把这条公告排进 TG 队列；TelegramChannel 是目标频道
	// （`@name` 或 `-100…`）。都不填就是只发站内。
	SyncTelegram    bool   `json:"sync_telegram"`
	TelegramChannel string `json:"telegram_channel"`
	// Draft 表示「先存着，别发」。草稿不出现任何读者面前、不推 TG；
	// 编辑草稿时把它改成 false 就是发布。已发布的公告不能再退回草稿
	// （撤回才是那个动作），见下面的判断。
	Draft bool `json:"draft"`
	// ShowOnPublic 控制该公告是否允许在未登录公开页（/api/status）展示，默认 false（10.2 #1）。
	ShowOnPublic bool   `json:"show_on_public"`
	ClientIP     string `json:"-"`
}

const (
	adtyPrivateTelegramMarker    = "@private"
	adtyNotificationMaxRunes     = 2000
	adtyNotificationMaxRawBytes  = 32 * 1024
	adtyNotificationMaxHTMLDepth = 64
)

var (
	adtyOpenSiteStatuses = []string{
		model.AdtySiteStatusActive,
		model.AdtySiteStatusClosing,
	}
	adtyRootTargetAudiences    = []string{"main_users", "all_site_owners", "site_users", "main_teams"}
	adtySubsiteTargetAudiences = []string{"site_users", "site_teams"}
	adtyNewTargetAudiences     = []string{"main_users", "all_site_owners", "site_users", "main_teams", "site_teams"}

	adtyNotificationFontSizeRegex = regexp.MustCompile(`^(\d+(?:\.\d+)?)(px|rem|em)$`)
	adtyNotificationHexColorRegex = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)
	adtyNotificationRGBColorRegex = regexp.MustCompile(`(?i)^rgb\(\s*(\d{1,3})\s*,\s*(\d{1,3})\s*,\s*(\d{1,3})\s*\)$`)
	adtyNotificationMultiNewlines = regexp.MustCompile(`\n{3,}`)
)

func isAdtyNotificationAllowedHTMLTag(tag string) bool {
	switch tag {
	case "p", "br", "div", "span", "strong", "b", "em", "i", "u", "h1", "h2", "h3", "ul", "ol", "li", "blockquote":
		return true
	default:
		return false
	}
}

func isAdtyNotificationDropSubtreeTag(tag string) bool {
	switch tag {
	case "script", "style", "iframe", "object", "embed", "applet", "noscript", "template", "svg", "math", "head", "title", "textarea", "xmp":
		return true
	default:
		return false
	}
}

func sanitizeAdtyNotificationStyle(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	order := make([]string, 0, 3)
	values := make(map[string]string, 3)
	for decl := range strings.SplitSeq(raw, ";") {
		prop, val, ok := strings.Cut(decl, ":")
		if !ok {
			continue
		}
		prop = strings.ToLower(strings.TrimSpace(prop))
		val = strings.TrimSpace(val)
		if prop == "" || val == "" {
			continue
		}
		var cleaned string
		switch prop {
		case "font-size":
			lowerVal := strings.ToLower(val)
			m := adtyNotificationFontSizeRegex.FindStringSubmatch(lowerVal)
			if m == nil {
				continue
			}
			num, err := strconv.ParseFloat(m[1], 64)
			if err != nil {
				continue
			}
			unit := m[2]
			px := num
			if unit == "rem" || unit == "em" {
				px = num * 16
			}
			if !(px >= 10 && px <= 32) {
				continue
			}
			cleaned = m[1] + unit
		case "color":
			if adtyNotificationHexColorRegex.MatchString(val) {
				cleaned = strings.ToLower(val)
			} else if m := adtyNotificationRGBColorRegex.FindStringSubmatch(val); m != nil {
				r, errR := strconv.Atoi(m[1])
				g, errG := strconv.Atoi(m[2])
				b, errB := strconv.Atoi(m[3])
				if errR != nil || errG != nil || errB != nil || r < 0 || r > 255 || g < 0 || g > 255 || b < 0 || b > 255 {
					continue
				}
				cleaned = fmt.Sprintf("rgb(%d, %d, %d)", r, g, b)
			} else {
				continue
			}
		case "font-weight":
			lowerVal := strings.ToLower(val)
			switch lowerVal {
			case "normal", "bold", "400", "500", "600", "700":
				cleaned = lowerVal
			default:
				continue
			}
		default:
			continue
		}
		if _, exists := values[prop]; !exists {
			order = append(order, prop)
		}
		values[prop] = cleaned
	}
	if len(order) == 0 {
		return ""
	}
	var b strings.Builder
	for i, prop := range order {
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(prop)
		b.WriteString(": ")
		b.WriteString(values[prop])
	}
	return b.String()
}

// SanitizeAdtyNotificationHTML enforces a strict tag and inline-style whitelist
// for rich-text notifications, stripping scripts, event handlers, links, and
// any unknown tags or attributes.
func SanitizeAdtyNotificationHTML(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	ctxNode := &html.Node{Type: html.ElementNode, DataAtom: atom.Body, Data: "body"}
	nodes, err := html.ParseFragment(strings.NewReader(raw), ctxNode)
	if err != nil {
		return html.EscapeString(strings.TrimSpace(raw))
	}
	var b strings.Builder
	for _, n := range nodes {
		writeSanitizedAdtyHTMLNode(&b, n, 0)
	}
	return strings.TrimSpace(b.String())
}

func writeSanitizedAdtyHTMLNode(b *strings.Builder, n *html.Node, depth int) {
	if n == nil {
		return
	}
	switch n.Type {
	case html.TextNode:
		b.WriteString(html.EscapeString(n.Data))
	case html.ElementNode:
		tag := strings.ToLower(strings.TrimSpace(n.Data))
		if n.Namespace != "" || isAdtyNotificationDropSubtreeTag(tag) {
			return
		}
		if !isAdtyNotificationAllowedHTMLTag(tag) || depth >= adtyNotificationMaxHTMLDepth {
			for child := n.FirstChild; child != nil; child = child.NextSibling {
				writeSanitizedAdtyHTMLNode(b, child, depth+1)
			}
			return
		}
		var safeStyle string
		for _, attr := range n.Attr {
			if attr.Namespace == "" && strings.EqualFold(attr.Key, "style") {
				safeStyle = sanitizeAdtyNotificationStyle(attr.Val)
				break
			}
		}
		b.WriteByte('<')
		b.WriteString(tag)
		if safeStyle != "" {
			b.WriteString(` style="`)
			b.WriteString(html.EscapeString(safeStyle))
			b.WriteByte('"')
		}
		b.WriteByte('>')
		if tag == "br" {
			return
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			writeSanitizedAdtyHTMLNode(b, child, depth+1)
		}
		b.WriteString("</")
		b.WriteString(tag)
		b.WriteByte('>')
	}
}

// AdtyNotificationHTMLToPlainText extracts visible plain text from rich-text
// HTML for visible rune-count enforcement (<= 2000 runes).
func AdtyNotificationHTMLToPlainText(raw string) string {
	return extractAdtyNotificationHTMLText(raw, false)
}

func adtyNotificationHTMLToTelegramText(raw string) string {
	return extractAdtyNotificationHTMLText(raw, true)
}

func extractAdtyNotificationHTMLText(raw string, formatListItems bool) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	ctxNode := &html.Node{Type: html.ElementNode, DataAtom: atom.Body, Data: "body"}
	nodes, err := html.ParseFragment(strings.NewReader(raw), ctxNode)
	if err != nil {
		return strings.TrimSpace(raw)
	}
	var b strings.Builder
	for _, n := range nodes {
		writeAdtyHTMLPlainTextNode(&b, n, formatListItems, 0)
	}
	out := strings.ReplaceAll(b.String(), "\r\n", "\n")
	out = strings.ReplaceAll(out, "\r", "\n")
	out = strings.ReplaceAll(out, "\u00a0", " ")
	out = adtyNotificationMultiNewlines.ReplaceAllString(out, "\n\n")
	return strings.TrimSpace(out)
}

func writeAdtyHTMLPlainTextNode(b *strings.Builder, n *html.Node, formatListItems bool, depth int) {
	if n == nil || depth > adtyNotificationMaxHTMLDepth*2 {
		return
	}
	switch n.Type {
	case html.TextNode:
		b.WriteString(n.Data)
	case html.ElementNode:
		tag := strings.ToLower(strings.TrimSpace(n.Data))
		if n.Namespace != "" || isAdtyNotificationDropSubtreeTag(tag) {
			return
		}
		if tag == "br" {
			b.WriteByte('\n')
			return
		}
		isBlock := false
		switch tag {
		case "p", "div", "h1", "h2", "h3", "blockquote", "ul", "ol":
			isBlock = true
		}
		if isBlock || tag == "li" {
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
				b.WriteByte('\n')
			}
			if formatListItems && tag == "li" {
				b.WriteString("- ")
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			writeAdtyHTMLPlainTextNode(b, child, formatListItems, depth+1)
		}
		if isBlock || tag == "li" {
			if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
				b.WriteByte('\n')
			}
			if formatListItems && (tag == "p" || tag == "h1" || tag == "h2" || tag == "h3" || tag == "blockquote" || tag == "ul" || tag == "ol") {
				if !strings.HasSuffix(b.String(), "\n\n") {
					b.WriteByte('\n')
				}
			}
		}
	}
}

func ListAdtyManagedNotifications(issuerSiteID, start, limit int) ([]model.AdtyNotificationPublication, int64, error) {
	query := model.DB.Model(&model.AdtyNotificationPublication{}).Where("notice_kind IN ? AND issuer_site_id = ?", []string{"", model.AdtyNoticeKindPublication}, issuerSiteID)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	items := []model.AdtyNotificationPublication{}
	err := query.Order("id DESC").Offset(start).Limit(limit).Find(&items).Error
	return items, total, err
}

func adtyNotificationAuditSnapshot(row model.AdtyNotificationPublication) map[string]any {
	return map[string]any{
		"id":               row.Id,
		"issuer_site_id":   row.IssuerSiteId,
		"audience":         row.Audience,
		"target_audiences": row.TargetAudiences,
		"target_site_ids":  row.TargetSiteIDs,
		"target_site_id":   row.TargetSiteId,
		"target_site_name": row.TargetSiteName,
		"kind":             row.Kind,
		"title":            row.Title,
		"content_format":   row.ContentFormat,
		"business":         row.Business,
		"status":           row.Status,
		"show_on_public":   row.ShowOnPublic,
		"revision":         row.Revision,
		"telegram_channel": row.TelegramChannel,
	}
}

func SaveAdtyNotificationPublicationWithAudit(actorID int, issuer *model.AdtySite, id int, input AdtyNotificationInput, withdraw bool) (*model.AdtyNotificationPublication, string, error) {
	issuerID := 0
	if issuer != nil {
		issuerID = issuer.Id
		if issuer.Status == model.AdtySiteStatusClosing {
			return nil, "", ErrAdtySiteClosing
		}
	}
	row := model.AdtyNotificationPublication{IssuerSiteId: issuerID}
	var existing *model.AdtyNotificationPublication
	var beforeSnap map[string]any
	currentStatus := ""
	if id > 0 {
		if err := model.DB.Where("id = ? AND issuer_site_id = ?", id, issuerID).First(&row).Error; err != nil {
			return nil, "", err
		}
		existingCopy := row
		existing = &existingCopy
		beforeSnap = adtyNotificationAuditSnapshot(row)
		currentStatus = row.Status
		if input.Revision <= 0 {
			return nil, "", common.NewMessage("Invalid parameters")
		}
		if currentStatus == "withdrawn" {
			// 撤回的公告是历史记录，不是可编辑对象。
			return nil, "", common.NewMessage("Invalid parameters")
		}
		if currentStatus == "published" && input.Draft {
			// 已发布的不能退回草稿：那是「悄无声息地把它从所有人眼前拿走」，
			// 而撤回这个动作是显式且有历史的。
			return nil, "", common.NewMessage("Published announcements cannot be turned back into drafts")
		}
	} else {
		if withdraw || input.Revision != 0 {
			return nil, "", common.NewMessage("Invalid parameters")
		}
		var publisher model.User
		if err := model.DB.First(&publisher, actorID).Error; err != nil {
			return nil, "", err
		}
		row.PublisherId, row.PublisherName = actorID, publisher.Username
		row.Revision = 1
		// 草稿没有「发布时间」：它还没发。0 在界面上就是「还没发」。
		if !input.Draft {
			row.PublishedAt = time.Now().Unix()
		}
	}
	row.UpdatedAt, row.UpdatedBy = time.Now().Unix(), actorID
	verifyIssuerSiteTx := func(tx *gorm.DB) error {
		if issuer == nil {
			return nil
		}
		var current model.AdtySite
		if err := model.AdtyLockForUpdate(tx).Select("id", "owner_user_id", "status").Where("id = ?", issuerID).First(&current).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAdtySiteNotFound
			}
			return err
		}
		if current.OwnerUserId != actorID {
			return ErrAdtySiteNotOwner
		}
		if current.Status == model.AdtySiteStatusClosing {
			return ErrAdtySiteClosing
		}
		if current.Status != model.AdtySiteStatusActive {
			return ErrAdtySiteStatus
		}
		return nil
	}
	if withdraw {
		row.Status = "withdrawn"
		var auditEntry *model.AuditLog
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			if err := verifyIssuerSiteTx(tx); err != nil {
				return err
			}
			if err := model.UpdateAdtyNotificationPublicationTx(tx, &row, input.Revision); err != nil {
				return err
			}
			var auditErr error
			auditEntry, auditErr = appendAdtyOfficialAuditWithIPTx(tx, actorID, issuerID, "notification", strconv.Itoa(row.Id), "adty.notification.withdraw", "", "", input.ClientIP, beforeSnap, adtyNotificationAuditSnapshot(row), model.AuditResultSuccess)
			return auditErr
		})
		if err != nil {
			return &row, "", err
		}
		eventID := ""
		if auditEntry != nil {
			eventID = auditEntry.EventId
			deliverAdtyCommittedAudit(*auditEntry)
		} else {
			writeAdtyOfficialAuditWithIP(actorID, issuerID, "notification", strconv.Itoa(row.Id), "adty.notification.withdraw", "", "", input.ClientIP, beforeSnap, adtyNotificationAuditSnapshot(row), model.AuditResultSuccess)
		}
		return &row, eventID, nil
	}
	input.Title, input.Content, input.Business = strings.TrimSpace(input.Title), strings.TrimSpace(input.Content), strings.TrimSpace(input.Business)
	contentFormat := strings.ToLower(strings.TrimSpace(input.ContentFormat))
	if contentFormat == "" {
		contentFormat = "markdown"
	}
	if contentFormat != "markdown" && contentFormat != "html" {
		return nil, "", common.NewMessage("Invalid parameters")
	}
	if len(input.Content) > adtyNotificationMaxRawBytes {
		return nil, "", common.NewMessage("Notification content exceeds 32KB limit")
	}
	sourceContent, err := normalizeAdtyNotificationSourceContentWithDBErr(model.DB, row.Id, input.Content)
	if err != nil {
		return nil, "", err
	}
	visibleContent := sourceContent
	if contentFormat == "html" {
		sourceContent = SanitizeAdtyNotificationHTML(sourceContent)
		if len(sourceContent) > adtyNotificationMaxRawBytes {
			return nil, "", common.NewMessage("Notification content exceeds 32KB limit")
		}
		visibleContent = AdtyNotificationHTMLToPlainText(sourceContent)
	}
	if utf8.RuneCountInString(visibleContent) > adtyNotificationMaxRunes {
		return nil, "", common.NewMessage("Notification content must be at most 2000 characters")
	}
	// 草稿允许空标题空正文——「先存着、回头再写」正是它存在的理由，要求填满就等于
	// 没有草稿。但长度上限和类别/受众枚举始终要校验：那些是存储约束，不是完整度。
	if (!input.Draft && (input.Title == "" || strings.TrimSpace(visibleContent) == "")) ||
		utf8.RuneCountInString(input.Title) > 120 || utf8.RuneCountInString(input.Business) > 200 ||
		!slices.Contains([]string{"platform", "system", "maintenance", "rules"}, input.Kind) {
		return nil, "", common.NewMessage("Invalid parameters")
	}
	if adtyTextHasOutboundSecret(input.Title) || adtyTextHasOutboundSecret(visibleContent) {
		return nil, "", common.NewMessage("Notification content appears to contain sensitive credentials or secrets")
	}

	resolved, err := resolveAdtyNotificationTargets(issuer, issuerID, input, existing)
	if err != nil {
		return nil, "", err
	}

	row.Title, row.Content, row.ContentFormat, row.Business = input.Title, sourceContent, contentFormat, input.Business
	row.Kind, row.Audience, row.TargetSiteId, row.TargetSiteName = input.Kind, resolved.Audience, resolved.TargetSiteId, resolved.TargetSiteName
	row.TargetAudiences, row.TargetSiteIDs = resolved.TargetAudiences, resolved.TargetSiteIDs
	row.ShowOnPublic = input.ShowOnPublic && adtyNotificationAllowsShowOnPublic(row)
	row.Status = "published"
	if input.Draft {
		row.Status = "draft"
	}
	// 第一次从草稿变成发布时，发布时间才是「现在」。之后编辑已发布的公告
	// 不改它——那会把一条老公告在首页顶到最新。
	if row.Status == "published" && row.PublishedAt == 0 {
		row.PublishedAt = time.Now().Unix()
	}
	row.ReadKey = adtyNotificationVersion("publication:" + common.GetUUID())
	// 不勾同步就把频道一起清掉：留着上一轮的频道名，下次勾上会安静地发到
	// 一个没人预期的目标。
	// GAP-P2-03: When Telegram network delivery is disabled (ADTY_TELEGRAM_ALLOW_NETWORK != "1"),
	// ignore sync_telegram so announcements never accumulate dead Telegram outbox entries.
	if input.SyncTelegram && adtyTelegramNetworkEnabled() {
		ch := strings.TrimSpace(input.TelegramChannel)
		switch {
		case row.Audience == "team" || row.Audience == "user":
			row.TelegramChannel = adtyPrivateTelegramMarker
		case resolved.UsesTargetAudiences && (ch == "" || strings.EqualFold(ch, adtyPrivateTelegramMarker)):
			row.TelegramChannel = adtyPrivateTelegramMarker
		default:
			if issuer != nil || issuerID > 0 {
				return nil, "", common.NewMessage("Subsites cannot push announcements to shared public Telegram channels")
			}
			if !adtyValidPublicTelegramChannel(ch) || utf8.RuneCountInString(ch) > 128 {
				return nil, "", common.NewMessage("Invalid parameters")
			}
			row.TelegramChannel = ch
		}
	} else {
		row.TelegramChannel = ""
	}
	auditAction := "adty.notification.create"
	if id > 0 {
		auditAction = "adty.notification.update"
	}
	var auditEntry *model.AuditLog
	if err := model.DB.Transaction(func(tx *gorm.DB) error {
		if err := verifyIssuerSiteTx(tx); err != nil {
			return err
		}
		if id > 0 {
			if err := model.UpdateAdtyNotificationPublicationTx(tx, &row, input.Revision); err != nil {
				return err
			}
		} else if err := tx.Create(&row).Error; err != nil {
			return err
		}
		var auditErr error
		auditEntry, auditErr = appendAdtyOfficialAuditWithIPTx(tx, actorID, issuerID, "notification", strconv.Itoa(row.Id), auditAction, "", "", input.ClientIP, beforeSnap, adtyNotificationAuditSnapshot(row), model.AuditResultSuccess)
		return auditErr
	}); err != nil {
		return nil, "", err
	}
	eventID := ""
	if auditEntry != nil {
		eventID = auditEntry.EventId
		deliverAdtyCommittedAudit(*auditEntry)
	} else {
		writeAdtyOfficialAuditWithIP(actorID, issuerID, "notification", strconv.Itoa(row.Id), auditAction, "", "", input.ClientIP, beforeSnap, adtyNotificationAuditSnapshot(row), model.AuditResultSuccess)
	}
	if row.Status == "published" {
		// S05-P1-06: Never block the publish HTTP request on potentially slow LLM
		// translation calls. Only run synchronous fan-out when no Chinese translation
		// is required; otherwise execute translation + downstream fan-out asynchronously
		// in a tracked background goroutine.
		needsTranslation := adtyContainsChinese(strings.TrimSpace(row.Title)) || adtyContainsChinese(strings.TrimSpace(sourceContent))
		if !needsTranslation {
			if applyAdtyNotificationTranslation(&row, sourceContent, issuerID) {
				produceAdtySevereTodosForPublished(&row)
				if err := pushAdtyNotificationToTelegram(&row, issuer); err != nil {
					common.SysError(common.LogText("push notification %d to telegram failed: %s", row.Id, err.Error()))
				}
			}
		} else {
			pubCopy := row
			var issuerCopy *model.AdtySite
			if issuer != nil {
				cp := *issuer
				issuerCopy = &cp
			}
			GoAdtySafe("notification_publish_fanout", func() {
				if applyAdtyNotificationTranslation(&pubCopy, sourceContent, issuerID) {
					produceAdtySevereTodosForPublished(&pubCopy)
					if err := pushAdtyNotificationToTelegram(&pubCopy, issuerCopy); err != nil {
						common.SysError(common.LogText("push notification %d to telegram failed: %s", pubCopy.Id, err.Error()))
					}
				}
			})
		}
	}
	return &row, eventID, nil
}

func adtyNotificationAllowsShowOnPublic(row model.AdtyNotificationPublication) bool {
	if audiences := row.ParsedTargetAudiences(); len(audiences) > 0 {
		return slices.Contains(audiences, "main_users") || slices.Contains(audiences, "site_users")
	}
	switch row.Audience {
	case "all_users", "all_sites", "all", "site":
		return true
	default:
		return false
	}
}

func adtyNotificationTranslationKey(id int) string {
	return fmt.Sprintf("notification:%d", id)
}

func adtyNotificationTitleTranslationKey(id int) string {
	return fmt.Sprintf("notification-title:%d", id)
}

func adtyContainsChinese(text string) bool {
	for _, r := range text {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func NormalizeAdtyNotificationSourceContent(pubID int, content string) string {
	return normalizeAdtyNotificationSourceContentWithDB(model.DB, pubID, content)
}

func NormalizeAdtyNotificationSourceContents(rows []model.AdtyNotificationPublication) map[int]string {
	out := make(map[int]string, len(rows))
	if len(rows) == 0 {
		return out
	}
	engByPubID := map[int]string{}
	if model.DB != nil {
		hasTransTable, err := model.AdtyTableExists(model.DB, &model.AdtyTranslationHead{})
		if err != nil {
			common.SysError(common.LogText("check translation table for notification source normalization failed: %s", err.Error()))
		} else if hasTransTable {
			keys := make([]string, 0, len(rows))
			pubByKey := make(map[string]int, len(rows))
			for _, row := range rows {
				if row.Id > 0 {
					key := adtyNotificationTranslationKey(row.Id)
					keys = append(keys, key)
					pubByKey[key] = row.Id
				}
			}
			if len(keys) > 0 {
				var heads []model.AdtyTranslationHead
				if err := model.DB.Select("object_key", "english").Where("object_key IN ?", keys).Find(&heads).Error; err != nil {
					common.SysError(common.LogText("load translation heads for notification source normalization failed: %s", err.Error()))
				} else {
					for _, head := range heads {
						if pubID, ok := pubByKey[head.ObjectKey]; ok {
							engByPubID[pubID] = head.English
						}
					}
				}
			}
		}
	}
	for _, row := range rows {
		out[row.Id] = stripAdtyNotificationTranslationSuffix(row.Content, engByPubID[row.Id])
	}
	return out
}

func cutAdtySuffixFold(s, suffix string) (string, bool) {
	if len(s) < len(suffix) {
		return s, false
	}
	if !strings.EqualFold(s[len(s)-len(suffix):], suffix) {
		return s, false
	}
	return s[:len(s)-len(suffix)], true
}

func isAdtyTranslationNotReadyText(s string) bool {
	s = strings.TrimSpace(s)
	return strings.EqualFold(s, AdtyTranslationNotReady) || strings.EqualFold(s, adtyTranslationNotReadyEn)
}

func adtyNotReadyTranslationStatus(bodyNeedsEn bool, bodyHead *model.AdtyTranslationHead, bodyMatched bool, titleNeedsEn bool, titleHead *model.AdtyTranslationHead, titleMatched bool, fallback string) string {
	status := ""
	if bodyNeedsEn && bodyHead != nil && (bodyMatched || (strings.TrimSpace(bodyHead.SourceHash) == "" && strings.TrimSpace(bodyHead.Source) == "")) {
		if s := strings.TrimSpace(bodyHead.Status); s != "" && s != model.AdtyTranslationReady {
			status = s
		}
	}
	if titleNeedsEn && titleHead != nil && (titleMatched || (strings.TrimSpace(titleHead.SourceHash) == "" && strings.TrimSpace(titleHead.Source) == "")) {
		if s := strings.TrimSpace(titleHead.Status); s != "" && s != model.AdtyTranslationReady {
			if status == "" || (status == model.AdtyTranslationPending && s == model.AdtyTranslationFailed) {
				status = s
			}
		}
	}
	if status == "" {
		return fallback
	}
	return status
}

func stripAdtyNotificationTranslationSuffix(content, english string) string {
	content = strings.TrimSpace(content)
	if content == "" {
		return ""
	}
	notReadyMarkers := []string{AdtyTranslationNotReady, adtyTranslationNotReadyEn}
	var englishCandidates []string
	if eng := strings.TrimSpace(english); eng != "" {
		englishCandidates = append(englishCandidates, eng)
		if sanitized := SanitizeAdtyNotificationHTML(eng); sanitized != "" && sanitized != eng {
			englishCandidates = append(englishCandidates, sanitized)
		}
	}
	for {
		trimmed := false
		for _, sep := range []string{"\n\n", "\n"} {
			for _, marker := range notReadyMarkers {
				if before, ok := cutAdtySuffixFold(content, sep+marker); ok {
					content = strings.TrimSpace(before)
					trimmed = true
				}
			}
		}
		for _, candidate := range englishCandidates {
			if before, ok := strings.CutSuffix(content, "\n\n"+candidate); ok {
				content = strings.TrimSpace(before)
				trimmed = true
			}
		}
		if !trimmed {
			break
		}
	}
	return content
}

func normalizeAdtyNotificationSourceContentWithDB(db *gorm.DB, pubID int, content string) string {
	normalized, err := normalizeAdtyNotificationSourceContentWithDBErr(db, pubID, content)
	if err != nil {
		common.SysError(common.LogText("normalize notification %d source content failed: %s", pubID, err.Error()))
		return stripAdtyNotificationTranslationSuffix(content, "")
	}
	return normalized
}

func normalizeAdtyNotificationSourceContentWithDBErr(db *gorm.DB, pubID int, content string) (string, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return "", nil
	}
	english := ""
	if pubID > 0 && db != nil {
		hasTransTable, err := model.AdtyTableExists(db, &model.AdtyTranslationHead{})
		if err != nil {
			return "", err
		}
		if hasTransTable {
			var head model.AdtyTranslationHead
			res := db.Where("object_key = ?", adtyNotificationTranslationKey(pubID)).Limit(1).Find(&head)
			if res.Error != nil {
				return "", res.Error
			}
			if res.RowsAffected > 0 {
				english = head.English
			}
		}
	}
	return stripAdtyNotificationTranslationSuffix(content, english), nil
}

func adtyNotificationRevisionIsCurrent(id int, revision int64) bool {
	if id <= 0 || model.DB == nil {
		return false
	}
	var current struct {
		Revision int64
		Status   string
	}
	res := model.DB.Model(&model.AdtyNotificationPublication{}).
		Select("revision", "status").
		Where("id = ?", id).
		Limit(1).
		Find(&current)
	if res.Error != nil || res.RowsAffected == 0 {
		return false
	}
	if current.Status != "published" {
		return false
	}
	if revision > 0 && current.Revision != revision {
		return false
	}
	return true
}

func applyAdtyNotificationTranslation(row *model.AdtyNotificationPublication, sourceContent string, siteID int) bool {
	if row == nil || row.Id <= 0 || model.DB == nil {
		return false
	}
	if !adtyNotificationRevisionIsCurrent(row.Id, row.Revision) {
		return false
	}
	titleText := strings.TrimSpace(row.Title)
	bodyText := strings.TrimSpace(sourceContent)
	titleHasZH := adtyContainsChinese(titleText)
	bodyHasZH := adtyContainsChinese(bodyText)
	if !titleHasZH {
		if err := deleteAdtyNotificationTranslationHeadIfCurrent(row.Id, row.Revision, adtyNotificationTitleTranslationKey(row.Id)); err != nil {
			common.SysError(common.LogText("delete stale title translation head for notification %d failed: %s", row.Id, err.Error()))
			return false
		}
	}
	if !bodyHasZH {
		if err := deleteAdtyNotificationTranslationHeadIfCurrent(row.Id, row.Revision, adtyNotificationTranslationKey(row.Id)); err != nil {
			common.SysError(common.LogText("delete stale body translation head for notification %d failed: %s", row.Id, err.Error()))
			return false
		}
	}
	if !titleHasZH && !bodyHasZH {
		return adtyNotificationRevisionIsCurrent(row.Id, row.Revision)
	}
	if titleHasZH {
		if _, err := translateAdtyNotificationDynamic(row.Id, row.Revision, adtyNotificationTitleTranslationKey(row.Id), titleText, siteID); err != nil {
			common.SysError(common.LogText("translate notification %d title failed: %s", row.Id, err.Error()))
		}
	}
	if !bodyHasZH {
		return adtyNotificationRevisionIsCurrent(row.Id, row.Revision)
	}
	objectKey := adtyNotificationTranslationKey(row.Id)
	if _, err := translateAdtyNotificationDynamic(row.Id, row.Revision, objectKey, bodyText, siteID); err != nil {
		common.SysError(common.LogText("translate notification %d failed: %s", row.Id, err.Error()))
	}
	// R12-012: Write bilingual pub.Content under the same head -> pub lock order
	// as EditAdtyTranslation using the live locked head so concurrent human edits
	// (which do not bump pub.Revision) are never overwritten by stale results.
	current := false
	if err := withAdtyTranslationHeadLock(func(tx *gorm.DB) error {
		var head model.AdtyTranslationHead
		hasHead := model.AdtyLockForUpdate(tx).Where("object_key = ?", objectKey).Limit(1).Find(&head).RowsAffected > 0
		var pub model.AdtyNotificationPublication
		if model.AdtyLockForUpdate(tx).Where("id = ?", row.Id).Limit(1).Find(&pub).RowsAffected == 0 {
			return nil
		}
		if pub.Status != "published" || pub.Revision != row.Revision {
			return nil
		}
		bilingual := sourceContent
		if hasHead && head.Status == model.AdtyTranslationReady && strings.TrimSpace(head.English) != "" && adtyTranslationHeadMatchesSource(head, bodyText) {
			eng := strings.TrimSpace(head.English)
			if strings.EqualFold(strings.TrimSpace(pub.ContentFormat), "html") {
				eng = SanitizeAdtyNotificationHTML(eng)
			}
			if eng != "" && !strings.Contains(bilingual, eng) {
				bilingual = sourceContent + "\n\n" + eng
			}
		} else {
			if !strings.Contains(bilingual, AdtyTranslationNotReady) {
				bilingual = sourceContent + "\n\n" + AdtyTranslationNotReady
			}
			if !strings.Contains(strings.ToLower(bilingual), strings.ToLower(adtyTranslationNotReadyEn)) {
				bilingual += "\n\n" + adtyTranslationNotReadyEn
			}
		}
		if bilingual != pub.Content {
			if err := tx.Model(&pub).Update("content", bilingual).Error; err != nil {
				return err
			}
			row.Content = bilingual
		} else {
			row.Content = pub.Content
		}
		current = true
		return nil
	}); err != nil {
		common.SysError(common.LogText("persist notification %d bilingual content failed: %s", row.Id, err.Error()))
		return false
	}
	return current
}

func adtyTitleHasBilingualEnglish(title string) bool {
	_, after, ok := strings.Cut(title, " / ")
	if !ok {
		return false
	}
	after = strings.TrimSpace(after)
	return after != "" && !adtyContainsChinese(after) && adtyContainsASCIILatin(after) && !isAdtyTranslationNotReadyText(after)
}

func adtyBodyHasBilingualEnglish(body string, isHTML bool) bool {
	if isHTML {
		body = stripAdtyNotificationTranslationSuffix(adtyNotificationHTMLToTelegramText(SanitizeAdtyNotificationHTML(body)), "")
	}
	return adtyHasStandaloneEnglishParagraph(body)
}

func announceTelegramBodyWithDB(db *gorm.DB, row model.AdtyNotificationPublication) (string, error) {
	var bodyHead *model.AdtyTranslationHead
	var titleHead *model.AdtyTranslationHead
	if row.Id > 0 && db != nil {
		hasTransTable, err := model.AdtyTableExists(db, &model.AdtyTranslationHead{})
		if err != nil {
			return "", err
		}
		if hasTransTable {
			keys := []string{adtyNotificationTranslationKey(row.Id), adtyNotificationTitleTranslationKey(row.Id)}
			var heads []model.AdtyTranslationHead
			if err := db.Where("object_key IN ?", keys).Find(&heads).Error; err != nil {
				return "", err
			}
			for i := range heads {
				switch heads[i].ObjectKey {
				case keys[0]:
					h := heads[i]
					bodyHead = &h
				case keys[1]:
					h := heads[i]
					titleHead = &h
				}
			}
		}
	}
	rawContent := strings.TrimSpace(row.Content)
	bodySrc := stripAdtyNotificationTranslationSuffix(rawContent, "")
	bodyReady := false
	isHTML := strings.EqualFold(strings.TrimSpace(row.ContentFormat), "html")
	if bodyHead != nil {
		candidateSrc := stripAdtyNotificationTranslationSuffix(rawContent, bodyHead.English)
		if adtyTranslationHeadMatchesSource(*bodyHead, candidateSrc) {
			bodySrc = candidateSrc
			eng := strings.TrimSpace(bodyHead.English)
			if isHTML {
				eng = strings.TrimSpace(adtyNotificationHTMLToTelegramText(SanitizeAdtyNotificationHTML(eng)))
			}
			if bodyHead.Status == model.AdtyTranslationReady && eng != "" && !isAdtyTranslationNotReadyText(eng) {
				bodyReady = true
			}
		}
	}
	content := resolveAdtyNotificationDisplayContentWithHead(row, bodyHead)
	if isHTML {
		content = adtyNotificationHTMLToTelegramText(content)
	}
	content = adtyEnsureTelegramBilingualFallback(content)
	bodyStaticBilingual := bodyHead == nil && adtyBodyHasBilingualEnglish(bodySrc, isHTML)
	bodyNeedsNotReady := adtyContainsChinese(bodySrc) && !bodyReady && !bodyStaticBilingual
	rawTitle := strings.TrimSpace(row.Title)
	if rawTitle == "" {
		if content != "" && bodyNeedsNotReady && !strings.Contains(strings.ToLower(content), strings.ToLower(adtyTranslationNotReadyEn)) {
			content += "\n\n" + adtyTranslationNotReadyEn
		}
		return content, nil
	}
	title := rawTitle
	titleReady := false
	if titleHead != nil && titleHead.Status == model.AdtyTranslationReady && strings.TrimSpace(titleHead.English) != "" && adtyTranslationHeadMatchesSource(*titleHead, rawTitle) {
		titleEn := strings.TrimSpace(titleHead.English)
		if !isAdtyTranslationNotReadyText(titleEn) {
			titleReady = true
			if titleEn != rawTitle {
				title = rawTitle + " / " + titleEn
			}
		}
	}
	body := adtyEnsureTelegramBilingualFallback(title + "\n\n" + content)
	titleStaticBilingual := titleHead == nil && adtyTitleHasBilingualEnglish(rawTitle)
	titleNeedsNotReady := adtyContainsChinese(rawTitle) && !titleReady && !titleStaticBilingual
	if body != "" && (bodyNeedsNotReady || titleNeedsNotReady) {
		if !strings.Contains(strings.ToLower(body), strings.ToLower(adtyTranslationNotReadyEn)) {
			body += "\n\n" + adtyTranslationNotReadyEn
		}
	}
	return body, nil
}

func resolveAdtyNotificationDisplayContentWithHead(row model.AdtyNotificationPublication, head *model.AdtyTranslationHead) string {
	content := strings.TrimSpace(row.Content)
	isHTML := strings.EqualFold(strings.TrimSpace(row.ContentFormat), "html")
	if row.Id > 0 && head != nil && adtyContainsChinese(content) {
		currentSrc := stripAdtyNotificationTranslationSuffix(content, head.English)
		if head.Status == model.AdtyTranslationReady && strings.TrimSpace(head.English) != "" && !isAdtyTranslationNotReadyText(head.English) && adtyTranslationHeadMatchesSource(*head, currentSrc) {
			eng := strings.TrimSpace(head.English)
			if isHTML {
				eng = SanitizeAdtyNotificationHTML(eng)
			}
			src := strings.TrimSpace(head.Source)
			// Guard against legacy rows where title was stored in notification:<id>
			// while the body itself was pure English.
			if src != "" && src == strings.TrimSpace(row.Title) && !adtyContainsChinese(currentSrc) {
				if isHTML {
					return SanitizeAdtyNotificationHTML(content)
				}
				return content
			}
			if src == "" {
				src = currentSrc
			}
			if isHTML {
				src = SanitizeAdtyNotificationHTML(src)
			}
			if eng != "" && !strings.Contains(src, eng) {
				return src + "\n\n" + eng
			}
			if src != "" {
				return src
			}
		}
	}
	if isHTML {
		return SanitizeAdtyNotificationHTML(content)
	}
	return content
}
