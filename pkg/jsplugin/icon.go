package jsplugin

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"image/png"
	"io"
	"strings"
	"unicode"
)

// MaxIconDataURIBytes bounds an uploaded plugin logo. It is deliberately
// generous: the plugin source itself is capped at 1 MiB, so this only keeps a
// logo from dwarfing the plugin it decorates.
const (
	MaxIconDataURIBytes = 512 * 1024
	maxSVGXMLDepth      = 64
	maxIconPNGDimension = 8192
)

var pngSignature = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// DecodeIconDataURI parses a plugin logo shipped as a sidecar icon.svg or
// icon.png file and re-encoded by the uploader as
// data:image/png;base64,... or data:image/svg+xml;base64,.... It returns the
// media type and the raw image bytes. The admin UI renders logos only through
// <img>, which already blocks scripts and external loads; the SVG checks here
// are defense in depth so a hostile payload is rejected at upload instead of
// being stored.
func DecodeIconDataURI(icon string) (string, []byte, error) {
	if len(icon) > MaxIconDataURIBytes {
		return "", nil, fmt.Errorf("plugin icon must not exceed %d bytes", MaxIconDataURIBytes)
	}
	mediaType, payload, ok := strings.Cut(strings.TrimPrefix(icon, "data:"), ";base64,")
	if !strings.HasPrefix(icon, "data:") || !ok || (mediaType != "image/png" && mediaType != "image/svg+xml") {
		return "", nil, fmt.Errorf("plugin icon must be data:image/png;base64,... or data:image/svg+xml;base64,...")
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(payload)
	if err != nil {
		return "", nil, fmt.Errorf("plugin icon payload is not valid base64")
	}
	if err := ValidateIconImage(mediaType, decoded); err != nil {
		return "", nil, err
	}
	return mediaType, decoded, nil
}

// ValidateIconImage checks raw PNG or SVG bytes for a plugin logo. PNG must
// carry the PNG signature and decode cleanly via png.DecodeConfig. SVG must be
// well-formed XML rooted at svg within the SVG/XLink namespace whitelist,
// bounded in nesting depth, and free of scripts, animations, links, event
// handlers, directives, external references, url(...) calls, or CSS escapes.
func ValidateIconImage(mediaType string, data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("plugin icon payload is empty")
	}
	if len(data) > MaxIconDataURIBytes {
		return fmt.Errorf("plugin icon must not exceed %d bytes", MaxIconDataURIBytes)
	}
	if mediaType == "image/png" {
		if !bytes.HasPrefix(data, pngSignature) {
			return fmt.Errorf("plugin icon PNG payload is not a PNG image")
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxIconPNGDimension || cfg.Height > maxIconPNGDimension {
			return fmt.Errorf("plugin icon PNG payload is not a valid PNG image")
		}
		return nil
	}
	if mediaType != "image/svg+xml" {
		return fmt.Errorf("plugin icon must be image/png or image/svg+xml")
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	rootSeen := false
	xmlDepth := 0
	styleDepth := 0
	var styleBuf strings.Builder
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("plugin icon SVG is not well-formed XML")
		}
		switch element := token.(type) {
		case xml.Directive:
			return fmt.Errorf("plugin icon SVG must not contain a DOCTYPE or other directives")
		case xml.ProcInst:
			if element.Target != "xml" {
				return fmt.Errorf("plugin icon SVG must not contain processing instructions")
			}
		case xml.Comment:
			if styleDepth > 0 {
				return fmt.Errorf("plugin icon SVG style element must not contain XML comments")
			}
		case xml.StartElement:
			xmlDepth++
			if xmlDepth > maxSVGXMLDepth {
				return fmt.Errorf("plugin icon SVG exceeds maximum nesting depth %d", maxSVGXMLDepth)
			}
			if styleDepth > 0 {
				return fmt.Errorf("plugin icon SVG style element must not contain nested elements")
			}
			if !svgNamespaceAllowed(element.Name.Space) {
				return fmt.Errorf("plugin icon SVG must not use unsupported XML namespace %q", element.Name.Space)
			}
			local := strings.ToLower(element.Name.Local)
			if !rootSeen {
				if local != "svg" {
					return fmt.Errorf("plugin icon SVG root element must be svg")
				}
				rootSeen = true
			}
			if local == "script" || local == "foreignobject" || local == "set" || local == "a" || local == "image" || local == "feimage" || strings.HasPrefix(local, "animate") {
				return fmt.Errorf("plugin icon SVG must not contain %s elements", element.Name.Local)
			}
			if local == "style" {
				styleDepth++
				styleBuf.Reset()
			}
			for _, attr := range element.Attr {
				if attr.Name.Space == "xmlns" || (attr.Name.Space == "" && attr.Name.Local == "xmlns") {
					continue
				}
				attrLocal := strings.ToLower(attr.Name.Local)
				if strings.HasPrefix(attrLocal, "on") {
					return fmt.Errorf("plugin icon SVG must not contain event handler attributes")
				}
				if attrLocal == "href" {
					trimmed := strings.TrimSpace(attr.Value)
					if !strings.HasPrefix(trimmed, "#") || svgValueReferencesExternal(trimmed) {
						return fmt.Errorf("plugin icon SVG %s element must not reference external resources", element.Name.Local)
					}
				}
				if attrLocal == "style" && svgStyleIsUnsafe(attr.Value) {
					return fmt.Errorf("plugin icon SVG must not reference scripts or external resources")
				}
				if svgValueReferencesExternal(attr.Value) {
					return fmt.Errorf("plugin icon SVG must not reference scripts or external resources")
				}
			}
		case xml.EndElement:
			if xmlDepth > 0 {
				xmlDepth--
			}
			if strings.ToLower(element.Name.Local) == "style" && styleDepth > 0 {
				styleDepth--
				if styleDepth == 0 {
					if svgStyleIsUnsafe(styleBuf.String()) {
						return fmt.Errorf("plugin icon SVG must not reference scripts or external resources")
					}
					styleBuf.Reset()
				}
			}
		case xml.CharData:
			if styleDepth > 0 {
				styleBuf.Write(element)
			}
		}
	}
	if styleBuf.Len() > 0 && svgStyleIsUnsafe(styleBuf.String()) {
		return fmt.Errorf("plugin icon SVG must not reference scripts or external resources")
	}
	if !rootSeen {
		return fmt.Errorf("plugin icon SVG root element must be svg")
	}
	return nil
}

func svgNamespaceAllowed(namespace string) bool {
	switch namespace {
	case "", "http://www.w3.org/2000/svg", "http://www.w3.org/1999/xlink":
		return true
	default:
		return false
	}
}

func stripCSSComments(value string) string {
	if !strings.Contains(value, "/*") {
		return value
	}
	var b strings.Builder
	b.Grow(len(value))
	for i := 0; i < len(value); {
		if i+1 < len(value) && value[i] == '/' && value[i+1] == '*' {
			end := strings.Index(value[i+2:], "*/")
			if end < 0 {
				break
			}
			i += 2 + end + 2
			continue
		}
		b.WriteByte(value[i])
		i++
	}
	return b.String()
}

func compactSVGValue(value string) string {
	return strings.Map(func(character rune) rune {
		if unicode.IsSpace(character) || unicode.IsControl(character) {
			return -1
		}
		return unicode.ToLower(character)
	}, value)
}

func svgStyleIsUnsafe(value string) bool {
	if strings.ContainsRune(value, '\\') {
		return true
	}
	stripped := stripCSSComments(value)
	compact := compactSVGValue(stripped)
	return strings.Contains(compact, "@import") || svgCompactReferencesExternal(compact) || svgValueReferencesExternal(value)
}

func svgValueReferencesExternal(value string) bool {
	if svgCompactReferencesExternal(compactSVGValue(value)) {
		return true
	}
	if strings.Contains(value, "/*") {
		return svgCompactReferencesExternal(compactSVGValue(stripCSSComments(value)))
	}
	return false
}

func svgCompactReferencesExternal(compact string) bool {
	return strings.Contains(compact, "javascript:") ||
		strings.Contains(compact, "vbscript:") ||
		strings.Contains(compact, "data:") ||
		strings.Contains(compact, "blob:") ||
		strings.Contains(compact, "http://") ||
		strings.Contains(compact, "https://") ||
		strings.Contains(compact, "//") ||
		strings.Contains(compact, "url(")
}
