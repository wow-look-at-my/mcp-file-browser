package server

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/wow-look-at-my/mcp-file-browser/internal/engine"
	"github.com/wow-look-at-my/mcp-file-browser/internal/tree"
)

func TestEveryStaleAnswerSaysSo(t *testing.T) {
	for want, v := range map[string]engine.View{
		"reports changes late":            {Info: engine.Info{Late: true}},
		"dropped change events":           {Info: engine.Info{Lost: true}},
		"missing in these totals: no nfs": {Missing: []string{"no nfs"}},
		"may not read this directory":     {Dir: &tree.Dir{Unreadable: true}},
	} {
		if v.Dir == nil {
			v.Dir = &tree.Dir{}
		}
		var b strings.Builder
		caveats(&b, v)
		assert.Contains(t, b.String(), want)
		assert.Equal(t, 1, strings.Count(b.String(), "WARNING"), want)
	}
	var b strings.Builder
	caveats(&b, engine.View{Dir: &tree.Dir{}})
	assert.Empty(t, b.String(), "a current answer has no warning")
}
