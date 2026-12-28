package server

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/wow-look-at-my/mcp-file-browser/internal/engine"
	"github.com/wow-look-at-my/mcp-file-browser/internal/tree"
)

func TestEveryStaleAnswerSaysSo(t *testing.T) {
	for want, v := range map[string]engine.View{
		"reports changes late":        {Info: engine.Info{Late: true}},
		"dropped change events":       {Info: engine.Info{Lost: true}},
		"no live updates (no kernel)": {Info: engine.Info{WatchError: errors.New("no kernel")}},
		"max_user_marks":              {Info: engine.Info{LimitReached: true}},
		"has no watcher":              {Dir: &tree.Dir{Unwatched: true}},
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
