package plugin_test

import (
	"errors"
	"slices"
	"testing"

	"bge.invalid/engine/examples/demo"
	"bge.invalid/engine/kernel/exec"
	"bge.invalid/engine/plugin"
)

func TestResolve(t *testing.T) {
	failed := plugin.Game{ID: "OFFLINE", Books: []string{"OFFLINE"}, Load: func(root string) (exec.Factory, error) {
		if root != "installed" {
			t.Fatal("wrong root")
		}
		return demo.Factory(), errors.New("invalid installation")
	}}
	mismatch := plugin.Game{ID: "OTHER", Load: demo.Game().Load}
	for _, bad := range []plugin.Game{mismatch, {ID: "DEMO", Books: []string{"DEMO"}}, {ID: ""}} {
		if fs, books, err := plugin.Resolve("", demo.Game(), bad); err == nil || fs != nil || books != nil {
			t.Fatal("accepted invalid composition")
		}
	}
	fs, books, err := plugin.Resolve("installed", failed, plugin.Game{ID: "RULES", Books: []string{"BASE", "EXTRA"}}, demo.Game())
	if err != nil || !slices.Equal(books, []string{"OFFLINE", "BASE", "EXTRA", "DEMO"}) || len(fs) != 1 || fs[0].Versions != demo.Factory().Versions {
		t.Fatal("admission must be independent of registration")
	}
}
