package conformance

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Run the host's white-box DEMO suite with only the factory redirected.
// The public example cannot inspect steps, replay or restore checkpoints.
func TestExistingDemoEngine(t *testing.T) {
	s := goDemo(t)
	original, err := filepath.Abs("../../host/demo_test.go")
	check(t, err)
	src, err := os.ReadFile(original)
	check(t, err)
	site := []byte("e, err := demo.Factory().Open(")
	if bytes.Count(src, site) != 1 {
		t.Fatal("DEMO factory site changed")
	}
	src = bytes.Replace(src, []byte(`"testing"`), []byte("\"testing\"\n\"bge.invalid/engine/provider/remote\""), 1)
	binding := fmt.Sprintf(`pins := demo.Factory()
 f, stop, err := remote.OpenManaged(remote.Spec{Command:%q, Versions:pins.Versions, Privacy:pins.Privacy})
 if err != nil { t.Fatal(err) }
 t.Cleanup(func() { if err := stop(); err != nil { t.Error(err) } })
 e, err := f.Open(`, s.Command)
	src = bytes.Replace(src, site, []byte(binding), 1)
	dir := t.TempDir()
	copyPath := filepath.Join(dir, "demo_test.go")
	check(t, os.WriteFile(copyPath, src, 0600))
	data, err := json.Marshal(map[string]any{"Replace": map[string]string{original: copyPath}})
	check(t, err)
	overlay := filepath.Join(dir, "overlay.json")
	check(t, os.WriteFile(overlay, data, 0600))
	cmd := exec.Command("go", "test", "-overlay", overlay, "-count=1", "-json", "-run", "^TestEngine", "../../host")
	hidden(cmd)
	b, err := cmd.Output()
	if err != nil {
		t.Fatalf("remote DEMO suite: %v\n%s", err, b)
	}
	// A renamed or skipped suite would also give go test a zero exit code.
	passed := map[string]bool{}
	events := json.NewDecoder(bytes.NewReader(b))
	for events.More() {
		var event struct{ Action, Test string }
		check(t, events.Decode(&event))
		if event.Action == "pass" {
			passed[event.Test] = true
		}
	}
	for _, name := range []string{
		"TestEngineTranscript", "TestEngineTranscript/opening_checkpoint",
		"TestEngineTranscript/terminal_checkpoint", "TestEngineDenialsAndDamagedReplay",
	} {
		if !passed[name] {
			t.Errorf("missing remote DEMO assertion group %s", name)
		}
	}
}
