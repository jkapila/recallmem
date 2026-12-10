package brief

import (
	"strings"
	"testing"
)

func TestPromptCapsCurrentState(t *testing.T) {
	if !strings.Contains(briefPromptTemplate, "At most 10 bullets, newest first") {
		t.Fatal("brief prompt lost the Current state 10-bullet rule")
	}
}
