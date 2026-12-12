package app

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"

	goldenv1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/golden/v1"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const updateGoldenCmd = "cd clientcore && CGO_ENABLED=0 go test ./app -run TestScreenGoldens -update"

var updateGolden = flag.Bool("update", false, "update testdata/screens/*.golden.pb golden files")

type screenProbe struct {
	Name   string          `json:"name"`
	Screen json.RawMessage `json:"screen"`
}

type fixtureStep struct {
	Event json.RawMessage `json:"event"`
	Views []screenProbe   `json:"views,omitempty"`
}

type fixtureInput struct {
	Steps []fixtureStep `json:"steps"`
}

func unmarshalGoldenJSON[T any, PT interface {
	*T
	proto.Message
}](t testing.TB, raw json.RawMessage) PT {
	t.Helper()
	var msg T
	if err := protojson.Unmarshal(raw, PT(&msg)); err != nil {
		t.Fatalf("protojson unmarshal %T: %v\ninput=%s", msg, err, string(raw))
	}
	return PT(&msg)
}

func formatGoldenDiffJSON(msg proto.Message) string {
	out, err := (protojson.MarshalOptions{
		Multiline: true,
		Indent:    "  ",
	}).Marshal(msg)
	if err != nil {
		return "<marshal error: " + err.Error() + ">"
	}
	return string(out)
}

func TestScreenGoldens(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata", "screens")
	inputs, err := filepath.Glob(filepath.Join(dir, "*.input.json"))
	if err != nil {
		t.Fatalf("glob inputs: %v", err)
	}
	if len(inputs) == 0 {
		t.Fatalf("no *.input.json fixtures found in %s", dir)
	}
	sort.Strings(inputs)

	detMarshal := proto.MarshalOptions{Deterministic: true}

	for _, inPath := range inputs {
		base := filepath.Base(inPath)
		name := base[:len(base)-len(".input.json")]
		goldenPBPath := filepath.Join(dir, name+".golden.pb")

		t.Run(name, func(t *testing.T) {
			rawIn, err := os.ReadFile(inPath)
			if err != nil {
				t.Fatalf("read input: %v", err)
			}
			var in fixtureInput
			if err := json.Unmarshal(rawIn, &in); err != nil {
				t.Fatalf("parse input: %v", err)
			}

			c := New()
			defer c.Close()

			var extraProbes []renderProbe
			for _, step := range in.Steps {
				for _, probe := range step.Views {
					sc := unmarshalGoldenJSON[corev1.Screen](t, probe.Screen)
					target := screenTargetForRequest(sc)
					if target == corev1.ScreenTarget_SCREEN_TARGET_UNSPECIFIED {
						continue
					}
					extraProbes = append(extraProbes, renderProbe{
						target: target,
						label:  "view:" + probe.Name,
						screen: sc,
					})
				}
			}
			guard := newRenderCompletenessGuard(c, extraProbes...)

			actualPB := &goldenv1.ScreenGoldenFile{
				Steps: make([]*goldenv1.ScreenGoldenStep, 0, len(in.Steps)),
			}
			seenViews := make(map[string]int)

			for i, step := range in.Steps {
				ev := unmarshalGoldenJSON[corev1.Event](t, step.Event)
				effects := guard.Dispatch(t, fmt.Sprintf("%s#step%d", name, i), ev)
				stepPB := &goldenv1.ScreenGoldenStep{
					Effects: effects,
				}
				if len(step.Views) > 0 {
					// Sort view probes by name within a step so binary slice order is
					// deterministic and matches sorted-key iteration on all clients.
					probes := append([]screenProbe(nil), step.Views...)
					sort.Slice(probes, func(a, b int) bool { return probes[a].Name < probes[b].Name })
					stepPB.Views = make([]*goldenv1.ScreenGoldenView, 0, len(probes))
					for _, probe := range probes {
						if probe.Name == "" {
							t.Fatalf("step %d has empty view probe name", i)
						}
						if prevStep, dup := seenViews[probe.Name]; dup {
							t.Fatalf("duplicate view name %q (first at step %d, repeated at step %d)", probe.Name, prevStep, i)
						}
						seenViews[probe.Name] = i
						sc := unmarshalGoldenJSON[corev1.Screen](t, probe.Screen)
						vm, err := c.View(sc)
						if err != nil {
							t.Fatalf("step %d view %s: %v", i, probe.Name, err)
						}
						stepPB.Views = append(stepPB.Views, &goldenv1.ScreenGoldenView{
							Name:      probe.Name,
							ViewModel: vm,
						})
					}
				}
				actualPB.Steps = append(actualPB.Steps, stepPB)
			}

			if *updateGolden {
				gotPBBytes, err := detMarshal.Marshal(actualPB)
				if err != nil {
					t.Fatalf("marshal actual binary golden: %v", err)
				}
				if err := os.WriteFile(goldenPBPath, gotPBBytes, 0o644); err != nil {
					t.Fatalf("write golden pb: %v", err)
				}
				return
			}

			wantPBBytes, err := os.ReadFile(goldenPBPath)
			if err != nil {
				t.Fatalf("read binary golden %s (run `%s` to generate): %v", goldenPBPath, updateGoldenCmd, err)
			}
			var wantPB goldenv1.ScreenGoldenFile
			if err := proto.Unmarshal(wantPBBytes, &wantPB); err != nil {
				t.Fatalf("unmarshal binary golden %s (run `%s` to regenerate): %v", goldenPBPath, updateGoldenCmd, err)
			}
			if !proto.Equal(&wantPB, actualPB) {
				t.Fatalf("binary golden mismatch for %s (run `%s` to update):\n--- got ---\n%s\n--- want ---\n%s",
					goldenPBPath, updateGoldenCmd, formatGoldenDiffJSON(actualPB), formatGoldenDiffJSON(&wantPB))
			}
		})
	}
}
