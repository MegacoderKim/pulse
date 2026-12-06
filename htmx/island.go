package htmx

import (
	"encoding/json"
	"fmt"
	"html"
	"html/template"
	"strings"
)

const defaultIslandAttr = "data-pulse-island"

// IslandView holds a JSON-encoded payload suitable for rendering inside a
// hidden OOB carrier element (such as {{template "ui_island_payload" .}}).
type IslandView struct {
	AttrName string
	JSON     string
}

// SanitizeIslandAttr validates an HTML data-* attribute name for JS-island
// payloads, falling back to "data-pulse-island" when attrName is empty or
// contains unsafe characters.
func SanitizeIslandAttr(attrName string) string {
	attrName = strings.ToLower(strings.TrimSpace(attrName))
	if !strings.HasPrefix(attrName, "data-") || len(attrName) <= len("data-") {
		return defaultIslandAttr
	}
	for i := len("data-"); i < len(attrName); i++ {
		c := attrName[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isDigit && c != '-' {
			return defaultIslandAttr
		}
	}
	return attrName
}

// NewIslandView marshals v into JSON and returns an IslandView whose JSON
// string can be safely emitted in a Go html/template data-* attribute.
func NewIslandView(attrName string, v any) (IslandView, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return IslandView{}, fmt.Errorf("htmx: marshal island payload: %w", err)
	}
	return IslandView{
		AttrName: SanitizeIslandAttr(attrName),
		JSON:     string(raw),
	}, nil
}

// IslandPayload marshals v to JSON and returns an auto-escaped hidden carrier
// element (<span data-pulse-island="..."></span>) suitable for rendering into
// a Pulse reactive output without destroying a client-side JS widget's DOM.
func IslandPayload(attrName string, v any) (template.HTML, error) {
	view, err := NewIslandView(attrName, v)
	if err != nil {
		return "", err
	}
	// #nosec G203 -- AttrName is strictly allowlisted to data-[a-z0-9-]+ and JSON payload is HTML-attribute-escaped.
	return template.HTML(fmt.Sprintf(`<span %s="%s"></span>`, view.AttrName, html.EscapeString(view.JSON))), nil
}

// WrapIslandOOB marshals v and wraps the escaped island carrier inside an
// hx-swap-oob="innerHTML" container targeting targetID.
func WrapIslandOOB(targetID, attrName string, v any) (string, error) {
	payload, err := IslandPayload(attrName, v)
	if err != nil {
		return "", err
	}
	return WrapOOB("div", targetID, "innerHTML", string(payload)), nil
}
