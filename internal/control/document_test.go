package control

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func holdingView() (View, Runtime) {
	w1 := Window{Mode: Charge, PowerW: 200, From: at(12, 0, 5), Until: at(13, 0, 0), ID: 3<<8 | 1}
	w2 := Window{Mode: Discharge, PowerW: 400, From: at(15, 0, 0), Until: at(16, 0, 0), ID: 3<<8 | 2}
	active := w1
	v := View{
		Plan:     Plan{Revision: 3, AcceptedAt: at(12, 0, 5), Source: SourceCommand, Windows: []Window{w1, w2}},
		Windows:  []Window{w1, w2},
		Active:   &active,
		Recovery: RecoveryNone,
		Limits:   testLimits(),
	}
	r := Runtime{State: "holding", Since: at(12, 0, 12), LastReleaseReason: "start_up", LastReleaseAt: at(11, 58, 40)}
	return v, r
}

func TestDocumentGolden(t *testing.T) {
	holding, holdingRuntime := holdingView()
	w := Window{Mode: Discharge, PowerW: 400, From: at(13, 0, 0), Until: at(14, 0, 0), ID: 2<<8 | 1}

	tests := []struct {
		name string
		view View
		rt   Runtime
	}{
		{"empty", View{
			Plan:     Plan{Source: SourceNone, Windows: []Window{}},
			Recovery: RecoveryNone,
			Limits:   testLimits(),
		}, Runtime{State: "idle", Since: testNow}},
		{"holding", holding, holdingRuntime},
		{"rejected", View{
			Plan:     Plan{Revision: 2, AcceptedAt: at(11, 30, 0), Source: SourceCommand, Windows: []Window{w}},
			Windows:  []Window{w},
			Rejected: &Rejection{At: at(11, 45, 0), Reason: `window 1: mode "idle" is not charge or discharge`},
			Recovery: RecoveryNone,
			Limits:   testLimits(),
		}, Runtime{State: "idle", Since: at(11, 0, 0), LastReleaseReason: "window_ended", LastReleaseAt: at(11, 0, 0)}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Document(tc.view, tc.rt)
			if err != nil {
				t.Fatalf("Document error = %v", err)
			}
			golden, err := os.ReadFile(filepath.Join("testdata", "document", tc.name+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var want bytes.Buffer
			if err := json.Compact(&want, golden); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want.Bytes()) {
				t.Errorf("Document =\n%s\nwant\n%s", got, want.Bytes())
			}
		})
	}
}

func TestDocumentByteEqual(t *testing.T) {
	v1, r1 := holdingView()
	v2, r2 := holdingView()
	a, err := Document(v1, r1)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Document(v2, r2)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Errorf("equal views encoded differently:\n%s\n%s", a, b)
	}

	keys := []string{`"revision"`, `"accepted_at"`, `"source"`, `"windows"`, `"active"`, `"rejected"`, `"control"`}
	last := -1
	for _, k := range keys {
		i := bytes.Index(a, []byte(k))
		if i <= last {
			t.Fatalf("field %s at %d, want after %d (order %v)", k, i, last, keys)
		}
		last = i
	}
}

func TestDocumentWindowsDropEnded(t *testing.T) {
	s := NewStore(testLimits())
	mustCommand(t, s, plan(win("charge", "200", "", t13), win("discharge", "400", stamp(15, 0, 0), stamp(16, 0, 0))), testNow)

	doc, err := Document(s.View(at(13, 30, 0)), Runtime{State: "idle", Since: testNow})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Windows []struct {
			Mode  string `json:"mode"`
			Until string `json:"until"`
		} `json:"windows"`
		Active *struct{} `json:"active"`
	}
	if err := json.Unmarshal(doc, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Windows) != 1 || got.Windows[0].Mode != "discharge" || got.Windows[0].Until != stamp(16, 0, 0) {
		t.Errorf("windows = %+v, want only the 15:00-16:00 discharge window", got.Windows)
	}
	if got.Active != nil {
		t.Error("active is not null between windows")
	}
}

func TestRecoveredIgnoresLastRelease(t *testing.T) {
	v, r := holdingView()
	doc, err := Document(v, r)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := ParseRecovered(doc, testNow, testLimits())
	if err != nil {
		t.Fatalf("ParseRecovered error = %v", err)
	}
	want := []Window{
		{Mode: Charge, PowerW: 200, From: at(12, 0, 5), Until: at(13, 0, 0)},
		{Mode: Discharge, PowerW: 400, From: at(15, 0, 0), Until: at(16, 0, 0)},
	}
	if !sameWindows(ws, want) {
		t.Errorf("windows = %+v, want %+v", ws, want)
	}
}
