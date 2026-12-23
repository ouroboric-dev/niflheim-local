// SPDX-FileCopyrightText: 2026 Bruno Guilhermo de Barros Valério
// SPDX-License-Identifier: AGPL-3.0-only

package niflheim

import (
	"os"
	"regexp"
	"testing"
)

// oldCommandNames matches the names `ygg` answered to before the command tree of the proposal
// `ygg-commands-from-scripts` (B-538, B-539): each now answers "unknown command".
var oldCommandNames = regexp.MustCompile("ygg (approve|reject|resume|retry|review|grade|score|record|report|status|metrics|board|pin|deps|starter|workspace)\\b|ygg runs rm")

// The architecture page tells a person which command renders the starter files: it may not name one that is gone.
func TestTheArchitecturePageNamesNoOldCommand(t *testing.T) {
	data, err := os.ReadFile("docs/architecture.md")
	if err != nil {
		t.Fatalf("read the architecture page: %v", err)
	}
	if m := oldCommandNames.FindString(string(data)); m != "" {
		t.Errorf("docs/architecture.md names the old command %q", m)
	}
}
