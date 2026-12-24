package holderstub_test

import (
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/tsukumogami/niwa/internal/callerplace"
	"github.com/tsukumogami/niwa/internal/testutil/holderstub"
)

const session = "11111111-1111-4111-8111-111111111111"

// The stand-in's record names its own process, with the fields asked for, and
// End ends that process and leaves the record.
func TestStartWritesItsOwnRecord(t *testing.T) {
	p, err := holderstub.Start(holderstub.Holder{
		SessionsDir: t.TempDir(), Session: session, Kind: "interactive", Entrypoint: "sdk-ts", Dir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.End()
	data, err := os.ReadFile(p.Record)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		PID                                    int
		SessionID, Kind, Entrypoint, ProcStart string
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("%v in %s", err, data)
	}
	if doc.PID != p.PID || doc.SessionID != session || doc.Kind != "interactive" || doc.Entrypoint != "sdk-ts" {
		t.Errorf("record %s doesn't have what was asked for", data)
	}
	info, err := callerplace.ReadProc(p.PID)
	if err != nil {
		t.Fatal(err)
	}
	if got := callerplace.CompareProcStart(doc.ProcStart, info.Start); got != callerplace.StartSame {
		t.Errorf("procStart %q isn't the process's own start", doc.ProcStart)
	}
	p.End()
	if _, err := callerplace.ReadProc(p.PID); !errors.Is(err, callerplace.ErrNoProcess) {
		t.Errorf("after End, reading the process gives %v; want ErrNoProcess", err)
	}
	if _, err := os.Stat(p.Record); err != nil {
		t.Errorf("the record didn't stay: %v", err)
	}
}

func TestStartLeavesOutEmptyFields(t *testing.T) {
	p, err := holderstub.Start(holderstub.Holder{SessionsDir: t.TempDir(), Session: session})
	if err != nil {
		t.Fatal(err)
	}
	defer p.End()
	data, err := os.ReadFile(p.Record)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"kind", "entrypoint"} {
		if _, has := doc[f]; has {
			t.Errorf("record %s has %s", data, f)
		}
	}
}

func TestStartRefuses(t *testing.T) {
	for name, h := range map[string]holderstub.Holder{
		"a field that isn't a plain word": {SessionsDir: t.TempDir(), Session: `a"b`},
		"no folder":                       {Session: session},
		"a folder that isn't there":       {SessionsDir: t.TempDir() + "/none", Session: session},
	} {
		if p, err := holderstub.Start(h); err == nil {
			p.End()
			t.Errorf("%s: started", name)
		}
	}
}
