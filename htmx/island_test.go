package htmx

import (
	"encoding/json"
	"html"
	"strings"
	"testing"
)

func TestSanitizeIslandAttr(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "data-pulse-island"},
		{"data-map", "data-map"},
		{"DATA-Chart-1", "data-chart-1"},
		{"data-", "data-pulse-island"},
		{"onclick", "data-pulse-island"},
		{`data-x" onclick="alert(1)`, "data-pulse-island"},
		{"data-bad_name", "data-pulse-island"},
	}
	for _, tc := range cases {
		if got := SanitizeIslandAttr(tc.in); got != tc.want {
			t.Errorf("SanitizeIslandAttr(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIslandPayloadAndWrapIslandOOB(t *testing.T) {
	type marker struct {
		City string  `json:"city"`
		ARR  float64 `json:"arr"`
	}
	frag, err := IslandPayload("data-map", marker{
		City: `Nairobi "HQ" <script>alert(1)</script>`,
		ARR:  4.63,
	})
	if err != nil {
		t.Fatalf("IslandPayload: %v", err)
	}
	s := string(frag)
	if !strings.HasPrefix(s, `<span data-map="`) || !strings.HasSuffix(s, `"></span>`) {
		t.Fatalf("unexpected carrier wrapper: %s", s)
	}
	if strings.Contains(s, "<script>") {
		t.Fatalf("raw script tag must be escaped: %s", s)
	}

	// Unescaping the attribute value recovers the exact JSON payload.
	inner := strings.TrimSuffix(strings.TrimPrefix(s, `<span data-map="`), `"></span>`)
	var decoded marker
	if err := json.Unmarshal([]byte(html.UnescapeString(inner)), &decoded); err != nil {
		t.Fatalf("unmarshal recovered JSON: %v", err)
	}
	if decoded.City != `Nairobi "HQ" <script>alert(1)</script>` || decoded.ARR != 4.63 {
		t.Fatalf("unexpected decoded payload: %+v", decoded)
	}

	// WrapIslandOOB emits an hx-swap-oob container with escaped targetID.
	oob, err := WrapIslandOOB(`map_payload`, "", map[string]any{"zoom": 5})
	if err != nil {
		t.Fatalf("WrapIslandOOB: %v", err)
	}
	if !strings.Contains(oob, `id="map_payload" hx-swap-oob="innerHTML"`) || !strings.Contains(oob, `data-pulse-island="`) {
		t.Fatalf("unexpected OOB payload: %s", oob)
	}

	// Non-JSON-marshalable values return a clear error.
	if _, err := IslandPayload("", make(chan int)); err == nil {
		t.Fatalf("expected marshal error for chan value")
	}
}
