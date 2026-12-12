package agentd

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSyncMode(t *testing.T) {
	config := json.RawMessage(`[{"id":"model","category":"model","currentValue":"a"},{"id":"mode","category":"mode","currentValue":"auto"}]`)
	got := string(syncMode(config, json.RawMessage(`{"currentModeId":"plan"}`)))
	if !strings.Contains(got, `"currentValue":"plan"`) || !strings.Contains(got, `"currentValue":"a"`) {
		t.Fatal(got)
	}
	for _, modes := range []string{``, `null`, `{"currentModeId":"auto"}`} {
		if got := syncMode(config, json.RawMessage(modes)); string(got) != string(config) {
			t.Fatalf("%q: %s", modes, got)
		}
	}
	if got := syncMode(nil, json.RawMessage(`{"currentModeId":"plan"}`)); got != nil {
		t.Fatalf("%s", got)
	}
}
