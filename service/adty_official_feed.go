package service

import (
	"cmp"
	"encoding/xml"
	"html"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/setting/console_setting"
)

type officialFeed struct {
	XMLName xml.Name
	Title   string          `xml:"title"`
	Entries []officialEvent `xml:"entry"`
	Channel *struct {
		Title string          `xml:"title"`
		Items []officialEvent `xml:"item"`
	} `xml:"channel"`
}

type officialEvent struct {
	ID          string           `xml:"id"`
	GUID        string           `xml:"guid"`
	Updated     string           `xml:"updated"`
	Published   string           `xml:"published"`
	PubDate     string           `xml:"pubDate"`
	Start       string           `xml:"start"`
	End         string           `xml:"end"`
	Title       string           `xml:"title"`
	Description officialFeedText `xml:"description"`
	Summary     officialFeedText `xml:"summary"`
	Content     officialFeedText `xml:"content"`
	Encoded     officialFeedText `xml:"encoded"`
	Status      string           `xml:"status"`
}

// Atom allows inline XHTML. A plain string field would silently discard a
// resolution inside a nested element while keeping the original outage title.
type officialFeedText string

func (text *officialFeedText) UnmarshalXML(d *xml.Decoder, _ xml.StartElement) error {
	var body strings.Builder
	for depth := 1; depth > 0; {
		token, err := d.Token()
		if err != nil {
			return err
		}
		switch v := token.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			body.Write(v)
			body.WriteByte(' ')
		}
	}
	*text = officialFeedText(body.String())
	return nil
}

// A resolution can omit the original product or region. Select the current
// revision of each incident before checking its scope. Unrelated entries
// without a stable ID must remain independent.
func (f *officialFeed) currentEvents(now int64) []officialEvent {
	entries := f.Entries
	if f.Channel != nil {
		entries = f.Channel.Items
	}
	type revision struct {
		index int
		at    time.Time
	}
	latest := make(map[string]revision)
	current := make([]officialEvent, 0, len(entries))
	for _, item := range entries {
		var at time.Time
		if date := strings.TrimSpace(cmp.Or(item.Updated, item.Published, item.PubDate)); date != "" {
			var err error
			at, err = time.Parse(time.RFC3339, date)
			if err != nil {
				// Azure publishes RFC 822 dates with a single Z for UTC.
				if prefix, ok := strings.CutSuffix(date, " Z"); ok {
					date = prefix + " +0000"
				}
				at, err = mail.ParseDate(date)
			}
			if err != nil || at.Unix() > now {
				continue
			}
		}
		if id := strings.TrimSpace(cmp.Or(item.ID, item.GUID)); id != "" {
			if prev, ok := latest[id]; ok {
				if at.After(prev.at) {
					current[prev.index] = item
					latest[id] = revision{prev.index, at}
				}
				continue
			}
			latest[id] = revision{len(current), at}
		}
		current = append(current, item)
	}
	return current
}

var (
	// Prefer the full regional identifier over a matching suffix such as
	// Central US inside South Central US, or a prefix such as East US in East US 2.
	officialRegionName = regexp.MustCompile(`\b(?:(?:(?:south|north|east|west) )?(?:central|east|west) us(?: [0-9]+)?|uk (?:south|west)|(?:north|west) europe|(?:east|southeast) asia|` +
		`(?:japan|canada|australia|brazil|india|france|germany|korea|south africa|switzerland|norway|uae|china|italy|spain|mexico|new zealand|austria|sweden|poland|israel|indonesia|malaysia|chile|taiwan|belgium|denmark|finland) (?:north|south|east|west|central|southeast|northeast|northwest|west central|north east)(?: [0-9]+)?|` +
		`(?:us|eu|ca|me|af|ap|sa|cn|asia|europe|northamerica|southamerica|australia|africa)-(?:[a-z]+-)*[a-z]+(?:-?[0-9]+)?)\b`)
	officialMarkup     = regexp.MustCompile(`<[^>]*>`)
	officialUnresolved = regexp.MustCompile(`\b(?:not|hasn't|haven't|isn't|will be|expected to be) (?:yet |been |fully |completely )*(?:resolved|restored|recovered|completed?|ended|fixed|mitigated|closed)\b`)
	officialResolved   = regexp.MustCompile(`\b(resolved|restored|recovered|(?:maintenance|incident|outage) (?:is |has |been )*completed?|ended|fixed|mitigated|closed|cancell?ed|` +
		`post[ -]?mortem|post[ -]?incident review|(?:back|returned) to normal|(?:fully )?operational again|unaffected|not (?:currently )?affected|no longer (affected|experiencing)|all (systems|services) operational)\b|` +
		`已(?:经)?(?:解决|修复|恢复|结束|取消)|恢复正常|维护(?:已完成|结束)|^\s*completed\s*$`)
	// A restriction can name a new region outside the known vocabulary.
	officialRestrictedScope = regexp.MustCompile(`\b(?:(?:limited|restricted|confined|isolated) to\b|(?:affected|impacted) (?:region|location)s?\s*:|only .{1,100} (?:is|are) (?:affected|impacted)\b)`)
	officialPartialRecovery = regexp.MustCompile(`\b(?:partially|partial (?:recovery|resolution|restoration|mitigation)|partly|(?:some|most) (?:users|requests|customers|regions|services)|subset|portion|mitigation (?:step|phase)|(?:first|initial) (?:step|phase)|gradually|in stages|remaining (?:errors|impact))\b|部分(?:已)?(?:恢复|缓解|修复)|逐步|分批`)
	officialSubjectChange   = regexp.MustCompile(`\band ((?:the )?(?:apis?\b|web(?:site| app| chat)?\b|mobile\b|app\b|azure |amazon ))`)
	officialAffectedRegion  = regexp.MustCompile(`\b(?:affected|affecting|impacted|impacting|limited to)\b`)
	officialAPI             = regexp.MustCompile(`\bapis?\b`)
	officialNonAPI          = regexp.MustCompile(`\b(?:web(?:site| app| chat)?|chat|mobile|app)\b|网页|网站|客户端`)
	officialAPIAvailable    = regexp.MustCompile(`\bapis? (?:is |are |remains? |still |fully |services? )*(?:available|operational|working normally)\b|api\s*(?:仍然?|依旧)?(?:正常|可用)`)
	officialClause          = regexp.MustCompile(`[.!?;,。！？，；]|\b(?:but|however|whereas|while)\b|但是|但`)
	officialDenial          = regexp.MustCompile(`\b(no|not|without|never|isn't|aren't|doesn't|didn't|unaffected)\b|暂无|没有|并无|无(?:任何|服务|故障|中断|维护|异常|性能)|未(?:发现|发生|出现|受到|受|检测到)|不(?:存在|受|影响)`)
	officialMaintenance     = regexp.MustCompile(`\bmaintenance\b|维护`)
	officialMaintaining     = regexp.MustCompile(`\b(in progress|underway|ongoing|started|begun|in effect|active|under maintenance|undergoing maintenance|performing maintenance)\b|正在(?:进行)?维护|维护(?:进行)?中|维护已开始`)
	officialPlanned         = regexp.MustCompile(`\b(scheduled|upcoming|planned|plan to|future|tomorrow|will|expected|next week)\b|计划|安排|即将|预计|将于|将进行|预告|明天|下周`)
	officialBeforeStart     = regexp.MustCompile(`\b(will (be under|undergo|begin|start|commence|perform)|not (yet )?(started|begun|in progress)|(?:starts?|begins?|commences?) (?:at|on|in|tomorrow|next)|maintenance in [0-9]+ (?:minutes?|hours?|days?))\b|尚未开始|未开始|将于|即将|(?:分钟|小时|天)后开始`)
	officialOutage          = regexp.MustCompile(`\b(outage|service unavailable)\b|服务中断|服务不可用`)
	officialActive          = regexp.MustCompile(`\b(ongoing incident|investigating|identified|monitoring|degraded|disruption|degradation|increased error rates|elevated error rates|increased latencies)\b|性能下降|正在调查`)
)

func officialEventResolved(text string) bool {
	return officialResolved.MatchString(text) && !officialPartialRecovery.MatchString(text)
}

func officialFeedPlainText(text string) string {
	text = officialMarkup.ReplaceAllString(html.UnescapeString(text), " ")
	text = strings.ToLower(strings.Join(strings.Fields(text), " "))
	// Keep the impact adjacent to its subject in compound updates such as
	// "website outage and API degradation".
	text = officialSubjectChange.ReplaceAllString(text, ". $1")
	return officialUnresolved.ReplaceAllString(text, "ongoing incident")
}

// The feed or incident heading can supply a missing subject. A named region
// in an update overrides the heading and applies only to that clause.
type officialFeedScope struct {
	component     *regexp.Regexp
	deepSeekAPI   bool
	productPrefix string
	location      *regexp.Regexp
	region        string
}

func (scope officialFeedScope) matchesProduct(text string, inherited bool) bool {
	if scope.deepSeekAPI {
		return officialAPI.MatchString(text) || inherited && !officialNonAPI.MatchString(text)
	}
	if scope.component == nil || scope.component.MatchString(text) {
		return true
	}
	// A different explicit product (Azure Storage vs Azure OpenAI) replaces
	// the subject inherited from the heading.
	return inherited && (scope.productPrefix == "" || !strings.Contains(text, scope.productPrefix))
}

func (scope officialFeedScope) matchesLocation(text string, inherited bool) bool {
	if scope.location == nil {
		return true
	}
	if mentions := officialRegionName.FindAllString(text, -1); len(mentions) > 0 {
		return slices.Contains(mentions, scope.region)
	}
	if scope.location.MatchString(text) {
		return true
	}
	return inherited && !officialRestrictedScope.MatchString(text)
}

func (f *officialFeed) sample(source console_setting.OfficialSource, now int64) OfficialSample {
	impacts := make(officialImpacts)
	component := strings.ToLower(strings.Join(strings.Fields(source.Component), " "))
	if missingOfficialRegion(source) || (source.RequiresRegion() && component == "") {
		return impacts.sample(now)
	}
	var scope officialFeedScope
	// The DeepSeek preset has a vendor-wide title. Require an API subject
	// before inheriting its incident, even when the website is down.
	scope.deepSeekAPI = (component == "deepseek" || component == "deepseek api") &&
		strings.HasPrefix(console_setting.OfficialURLKey(source.URL), "https://status.deepseek.com/")
	if component != "" && !scope.deepSeekAPI {
		if prefix, _, ok := strings.Cut(component, " "); ok {
			scope.productPrefix = prefix + " "
		}
		scope.component = regexp.MustCompile(`(?:^|[^a-z0-9_])` + regexp.QuoteMeta(component) + `(?:$|[^a-z0-9_])`)
	}
	feedRegion := source.FeedRegion()
	scope.region = cmp.Or(feedRegion, strings.ToLower(strings.Join(strings.Fields(source.Region), " ")))
	if scope.region != "" {
		scope.location = regexp.MustCompile(`(?:^|[^\pL\pN_-])` + regexp.QuoteMeta(scope.region) + `(?:$|[^\pL\pN_ -]| [^0-9])`)
	}
	title := f.Title
	if f.Channel != nil {
		title = f.Channel.Title
	}
	title = officialFeedPlainText(title)
	feedProduct := scope.matchesProduct(title, false)
	regionInFeed := scope.matchesLocation(title, feedRegion != "")
	for _, item := range f.currentEvents(now) {
		until, active := officialEventWindow(item.Start, item.End, now)
		if !active {
			continue
		}
		heading := officialFeedPlainText(item.Title)
		state := officialFeedPlainText(strings.ReplaceAll(item.Status, "_", " "))
		if officialEventResolved(state) {
			continue
		}
		body := officialFeedPlainText(strings.Join([]string{
			string(item.Description), string(item.Summary), string(item.Content), string(item.Encoded),
		}, ". "))
		text := strings.Join([]string{state, heading, body}, ". ")
		if item.Start == "" && officialMaintenance.MatchString(text) {
			if officialBeforeStart.MatchString(text) || (officialPlanned.MatchString(text) && !officialMaintaining.MatchString(text)) {
				continue
			}
		}
		product := scope.matchesProduct(heading, feedProduct)
		region := scope.matchesLocation(heading, regionInFeed)
		// An explicit impact in the update can narrow either subject from the
		// heading. Unscoped follow-up sentences then cannot re-open that scope.
		// Recoveries of another product or region do not close this incident.
		for _, clause := range officialClause.Split(body, -1) {
			if officialEventResolved(clause) || officialDenial.MatchString(clause) {
				continue
			}
			if officialClauseImpact(clause) == "" && !officialAffectedRegion.MatchString(clause) && !officialRestrictedScope.MatchString(clause) {
				continue
			}
			if region && !scope.matchesLocation(clause, true) && scope.matchesProduct(clause, product) {
				region = false
				text = body
			}
			if product && !scope.matchesProduct(clause, true) && officialRestrictedScope.MatchString(clause) {
				product = false
				text = body
			}
		}
		var incident string
		for _, clause := range officialClause.Split(text, -1) {
			if !scope.matchesLocation(clause, region) || !scope.matchesProduct(clause, product) {
				continue
			}
			// A recovery closes only this incident in the requested scope.
			if officialEventResolved(clause) || scope.deepSeekAPI && officialAPIAvailable.MatchString(clause) && !officialPartialRecovery.MatchString(clause) {
				incident = ""
				break
			}
			if status := officialClauseImpact(clause); OfficialStatusSeverity(status) > OfficialStatusSeverity(incident) {
				incident = status
			}
		}
		if incident != "" {
			impacts.include(incident, until)
		}
	}
	return impacts.sample(now)
}

func officialClauseImpact(clause string) string {
	// "No ETA" after an outage does not cancel the outage itself.
	if denial := officialDenial.FindStringIndex(clause); denial != nil {
		clause = clause[:denial[0]]
	}
	switch {
	case strings.Contains(clause, "partial outage"), strings.Contains(clause, "部分服务中断"):
		return "partial_outage"
	case officialOutage.MatchString(clause):
		return "major_outage"
	case officialMaintenance.MatchString(clause):
		return "maintenance"
	case officialActive.MatchString(clause):
		return "degraded"
	}
	return ""
}
