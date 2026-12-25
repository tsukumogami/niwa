package authority

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tsukumogami/niwa/internal/attribution"

	// The reader of niwa v0.56.0, the release before niwa authority
	// change: that tag's internal/authority, copied unchanged (see the
	// directory's frozen.go for the commit).
	old "github.com/tsukumogami/niwa/internal/authority/testdata/v0560"
	// The reader of niwa v0.60.0, the latest release before the pass-on
	// right: that tag's internal/authority, copied unchanged (see the
	// directory's frozen.go for the commit).
	v060 "github.com/tsukumogami/niwa/internal/authority/testdata/v0600"
)

// The tests here hold this build's changed records to what an older niwa on
// the same host makes of them: valid, never wider than this build reads at
// the same level, and, once a removal is recorded, holding nothing removed
// whatever the config says later.

// compatRoles are the roles a generated record and policy draw from: two a
// record can list and one only a later config declares.
var compatRoles = []string{"builder", "coordinator", "reviewer"}

func compatSubset(r *rand.Rand, p float64) []Authority {
	out := []Authority{}
	for _, a := range knownAuthorities {
		if r.Float64() < p {
			out = append(out, a)
		}
	}
	return out
}

// compatBase is a record as dispatch could have written it: a level, some
// roles, and grant entries from --grant, the root share and the roles.
func compatBase(r *rand.Rand) Record {
	rec := Record{
		Schema:               SchemaV1,
		Present:              true,
		DispatchID:           testDispatchID,
		ParentDispatchSource: ParentSourceNone,
		Level:                Level(r.IntN(3)),
		LevelSource:          LayerWorkspace,
		LevelCeiling:         Autonomous,
		LevelCeilingSource:   LayerWorkspace,
		GrantCeiling:         Authorities(),
		GrantCeilingSource:   LayerWorkspace,
		Roles:                []string{},
		Grant:                []GrantEntry{},
		UnknownGrant:         []RawGrantEntry{},
		MayDispatch:          true,
		DispatchSource:       LayerRootShare,
		MCPServers:           []string{},
		MCPServersSource:     LayerRootShare,
	}
	for _, role := range compatRoles[:2] {
		if r.IntN(2) == 0 {
			rec.Roles = append(rec.Roles, role)
		}
	}
	for _, a := range knownAuthorities {
		var raw []string
		if r.Float64() < 0.4 {
			raw = append(raw, string(SourceDispatch))
		}
		if r.Float64() < 0.3 {
			raw = append(raw, string(RootShareSource(RootShareWorkspace)))
		}
		for _, role := range rec.Roles {
			if r.Float64() < 0.4 {
				raw = append(raw, string(RoleSource(role)))
			}
		}
		if len(raw) > 0 {
			rec.Grant = append(rec.Grant, GrantEntry{Authority: a, Sources: knownSources(raw)})
		}
	}
	return rec
}

// compatPolicy is a later config: any roles, any ceiling, a root share
// declared or not.
func compatPolicy(r *rand.Rand) Policy {
	p := Policy{Roles: map[string][]Authority{}}
	for _, role := range compatRoles {
		if r.Float64() < 0.8 {
			p.Roles[role] = compatSubset(r, 0.5)
		}
	}
	if r.Float64() < 0.9 {
		c := compatSubset(r, 0.8)
		p.BaseCeiling = &c
	}
	if r.Float64() < 0.2 {
		c := compatSubset(r, 0.7)
		p.OverlayCeiling = &c
	}
	if r.Float64() < 0.5 {
		p.RootDeclared = true
		g := compatSubset(r, 0.6)
		p.RootGrant = &g
	}
	return p
}

// compatCap is a dispatcher's cap, nil for a dispatch with none.
func compatCap(r *rand.Rand) *DispatcherCap {
	if r.IntN(2) == 0 {
		return nil
	}
	return &DispatcherCap{Held: compatSubset(r, 0.7), Level: CapLevel(Level(r.IntN(3)))}
}

func oldAuthorities(list []Authority) []old.Authority {
	out := make([]old.Authority, 0, len(list))
	for _, a := range list {
		out = append(out, old.Authority(a))
	}
	return out
}

func oldAuthorityList(list *[]Authority) *[]old.Authority {
	if list == nil {
		return nil
	}
	out := oldAuthorities(*list)
	return &out
}

func oldLevel(l *Level) *old.Level {
	if l == nil {
		return nil
	}
	v := old.Level(*l)
	return &v
}

// oldPolicy is p in the older build's types: the same fields, since the
// policy's shape didn't change.
func oldPolicy(p Policy) old.Policy {
	op := old.Policy{
		BaseLevel:      oldLevel(p.BaseLevel),
		OverlayLevel:   oldLevel(p.OverlayLevel),
		MachineLevel:   oldLevel(p.MachineLevel),
		BaseCeiling:    oldAuthorityList(p.BaseCeiling),
		OverlayCeiling: oldAuthorityList(p.OverlayCeiling),
		MachineCeiling: oldAuthorityList(p.MachineCeiling),
		Roles:          map[string][]old.Authority{},
		RootDeclared:   p.RootDeclared,
		RootLevel:      oldLevel(p.RootLevel),
		RootGrant:      oldAuthorityList(p.RootGrant),
		MCPServers:     p.MCPServers,
	}
	for role, list := range p.Roles {
		op.Roles[role] = oldAuthorities(list)
	}
	return op
}

func oldCap(c *DispatcherCap) *old.DispatcherCap {
	if c == nil {
		return nil
	}
	return &old.DispatcherCap{Held: oldAuthorities(c.Held), Level: oldLevel(c.Level)}
}

// readBoth reads b with this build's reader and the older one, failing the
// test when either can't, or when the two levels differ. The older build's
// show --json re-marshals what it read, so that has to work too.
func readBoth(t *testing.T, b []byte) (Record, old.Record) {
	t.Helper()
	rec, err := ParseRecord(b)
	if err != nil {
		t.Fatalf("this build can't read the record: %v\n%s", err, b)
	}
	orec, err := old.ParseRecord(b)
	if err != nil {
		t.Fatalf("the older build reads the record as %v\n%s", err, b)
	}
	if orec.Level.String() != rec.Level.String() {
		t.Fatalf("the older build reads level %s, this one %s\n%s", orec.Level, rec.Level, b)
	}
	if _, err := orec.MarshalJSON(); err != nil {
		t.Fatalf("the older build can't print the record: %v", err)
	}
	return rec, orec
}

// heldBoth is what each build holds for the record under p and cap.
func heldBoth(p Policy, cap *DispatcherCap, rec Record, orec old.Record) (newer, older []string) {
	for _, a := range HeldAuthorities(CurrentGrant(p, rec, cap)) {
		newer = append(newer, string(a))
	}
	for _, a := range old.HeldAuthorities(old.CurrentGrant(oldPolicy(p), orec, oldCap(cap))) {
		older = append(older, string(a))
	}
	return newer, older
}

// assertNoWider fails when the older build holds an authority this one
// doesn't.
func assertNoWider(t *testing.T, p Policy, cap *DispatcherCap, rec Record, orec old.Record, b []byte) {
	t.Helper()
	newer, older := heldBoth(p, cap, rec, orec)
	for _, a := range older {
		if !slices.Contains(newer, a) {
			t.Fatalf("the older build holds %s and this one doesn't (older %v, newer %v)\npolicy %+v cap %+v\n%s", a, older, newer, p, cap, b)
		}
	}
}

func marshalRecord(t *testing.T, rec Record) []byte {
	t.Helper()
	b, err := rec.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// compatRequest is one random change: some additions, some removals, a level
// move, or a mix, each judged against the live view under p or, now and
// then, against the record alone.
func compatRequest(r *rand.Rand, rec Record, p Policy, cap *DispatcherCap) ChangeRequest {
	var req ChangeRequest
	for _, a := range knownAuthorities {
		switch r.IntN(4) {
		case 0:
			req.Add = append(req.Add, a)
		case 1:
			req.Remove = append(req.Remove, a)
		}
	}
	if r.IntN(3) == 0 {
		l := Level(r.IntN(3))
		req.Level = &l
	}
	if r.IntN(4) != 0 {
		req.Held = HeldAuthorities(CurrentGrant(p, rec, cap))
	}
	return req
}

func TestFrozenReaderReadsChangedRecordsAsNoWider(t *testing.T) {
	by := []Actor{personAtTerminal, {Kind: ActorSession, SessionID: "session_abc-123", DispatchID: testParentID, Via: ViaCallerKey}, personNoTerminal}
	for seed := uint64(1); seed <= 400; seed++ {
		r := rand.New(rand.NewPCG(seed, 0x6e697761))
		rec := compatBase(r)
		at := changeAt
		steps := 1 + r.IntN(10)
		for step := 0; step < steps; step++ {
			p0, cap0 := compatPolicy(r), compatCap(r)
			req := compatRequest(r, rec, p0, cap0)
			at = at.Add(time.Minute)
			if _, err := Apply(&rec, req, at, by[r.IntN(len(by))]); err != nil {
				if errors.Is(err, ErrNoChange) {
					continue
				}
				t.Fatalf("seed %d step %d: %v", seed, step, err)
			}
			b := marshalRecord(t, rec)
			got, orec := readBoth(t, b)
			for k := 0; k < 6; k++ {
				assertNoWider(t, compatPolicy(r), compatCap(r), got, orec, b)
			}
			// The policy the change was made under, too.
			assertNoWider(t, p0, cap0, got, orec, b)
			rec = got
		}
	}
}

// removalBase holds merge-pr from --grant, close-issue from the root share,
// and cut-release from the coordinator role.
func removalBase() Record {
	rec := compatBase(rand.New(rand.NewPCG(0, 0)))
	rec.Level = Supervised
	rec.Roles = []string{"coordinator"}
	rec.Grant = []GrantEntry{
		{Authority: MergePR, Sources: []Source{SourceDispatch}},
		{Authority: CloseIssue, Sources: []Source{RootShareSource(RootShareWorkspace)}},
		{Authority: CutRelease, Sources: []Source{RoleSource("coordinator")}},
	}
	return rec
}

// generousPolicy gives every role every authority and declares a root share
// granting all of them, so anything a reader could find a source for is held.
func generousPolicy() Policy {
	all := Authorities()
	p := Policy{BaseCeiling: &all, RootDeclared: true, RootGrant: &all, Roles: map[string][]Authority{}}
	for _, role := range compatRoles {
		p.Roles[role] = Authorities()
	}
	return p
}

func olderHolds(t *testing.T, rec Record, p Policy) []string {
	t.Helper()
	b := marshalRecord(t, rec)
	got, orec := readBoth(t, b)
	assertNoWider(t, p, nil, got, orec, b)
	_, older := heldBoth(p, nil, got, orec)
	return older
}

func TestFrozenReaderHoldsNoRemovedAuthority(t *testing.T) {
	p := generousPolicy()
	rec := removalBase()
	if got := olderHolds(t, rec, p); !slices.Equal(got, []string{"merge-pr", "close-issue", "cut-release"}) {
		t.Fatalf("before any change the older build holds %v", got)
	}

	// Removing the authority granted at dispatch: the older build holds it
	// under no config, and, with something withheld, none of the roles'
	// authorities either.
	if _, err := Apply(&rec, ChangeRequest{Remove: []Authority{MergePR}}, changeAt, personAtTerminal); err != nil {
		t.Fatal(err)
	}
	if got := olderHolds(t, rec, p); !slices.Equal(got, []string{"close-issue"}) {
		t.Errorf("after removing merge-pr the older build holds %v, want close-issue alone", got)
	}

	// Removing the one the root share granted, while the root share still
	// grants it.
	if _, err := Apply(&rec, ChangeRequest{Remove: []Authority{CloseIssue}}, changeAt.Add(time.Minute), personAtTerminal); err != nil {
		t.Fatal(err)
	}
	if got := olderHolds(t, rec, p); len(got) != 0 {
		t.Errorf("after both removals the older build holds %v, want neither", got)
	}
	newer := HeldAuthorities(CurrentGrant(p, rec, nil))
	if !slices.Equal(newer, []Authority{CutRelease}) {
		t.Errorf("this build holds %v, want cut-release through its role", newer)
	}
}

func TestFrozenReaderHoldsAReAddedAuthorityAsADispatchSource(t *testing.T) {
	p := generousPolicy()
	for _, a := range []Authority{MergePR, CloseIssue, CutRelease} {
		t.Run(string(a), func(t *testing.T) {
			rec := removalBase()
			if _, err := Apply(&rec, ChangeRequest{Remove: []Authority{a}}, changeAt, personAtTerminal); err != nil {
				t.Fatal(err)
			}
			if got := olderHolds(t, rec, p); slices.Contains(got, string(a)) {
				t.Fatalf("after removing %s the older build still holds it: %v", a, got)
			}
			if _, err := Apply(&rec, ChangeRequest{Add: []Authority{a}}, changeAt.Add(time.Minute), personAtTerminal); err != nil {
				t.Fatal(err)
			}
			b := marshalRecord(t, rec)
			_, orec := readBoth(t, b)
			var sources []string
			for _, g := range orec.Grant {
				if string(g.Authority) == string(a) {
					for _, s := range g.Sources {
						sources = append(sources, string(s))
					}
				}
			}
			if !slices.Equal(sources, []string{"dispatch"}) {
				t.Errorf("the older build reads the re-added %s from %v, want dispatch alone", a, sources)
			}
			// Under every config: generous, one whose root share and roles
			// grant nothing, and one whose ceiling leaves it out.
			none := []Authority{}
			bare := Policy{BaseCeiling: p.BaseCeiling, RootDeclared: true, RootGrant: &none, Roles: map[string][]Authority{}}
			without := slices.DeleteFunc(Authorities(), func(x Authority) bool { return x == a })
			narrow := Policy{BaseCeiling: &without, Roles: p.Roles}
			for _, tc := range []struct {
				name  string
				q     Policy
				holds bool
			}{{"generous", p, true}, {"bare", bare, true}, {"ceiling without it", narrow, false}} {
				if got := olderHolds(t, rec, tc.q); slices.Contains(got, string(a)) != tc.holds {
					t.Errorf("%s config: the older build holds %v", tc.name, got)
				}
			}
		})
	}
}

func TestFrozenReaderWritesAnUnchangedRecordByteForByte(t *testing.T) {
	for seed := uint64(1); seed <= 200; seed++ {
		rec := compatBase(rand.New(rand.NewPCG(seed, 1)))
		b := marshalRecord(t, rec)
		if bytes.Contains(b, []byte(`"change"`)) {
			t.Fatalf("an unchanged record carries a change member:\n%s", b)
		}
		_, orec := readBoth(t, b)
		ob, err := orec.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		if !sameButGrantReasons(t, ob, b) {
			t.Fatalf("the older build writes an unchanged record differently:\n%s\n---\n%s", ob, b)
		}
	}
	orec, err := old.ParseRecord([]byte(goldenV1))
	if err != nil {
		t.Fatal(err)
	}
	if ob, _ := orec.MarshalJSON(); !sameButGrantReasons(t, ob, []byte(goldenV1)) {
		t.Errorf("the older build writes the golden record as\n%s", ob)
	}
}

// sameButGrantReasons says older and current are the same record: every
// member byte for byte except grant, whose entries must match in authority
// and sources. v0.56.0's grant entries predate grant reasons, so it writes
// them without reason and reason_source; that is the one difference allowed.
func sameButGrantReasons(t *testing.T, older, current []byte) bool {
	t.Helper()
	om, err := orderedMembers(older)
	if err != nil {
		t.Fatal(err)
	}
	cm, err := orderedMembers(current)
	if err != nil {
		t.Fatal(err)
	}
	if len(om) != len(cm) {
		return false
	}
	type entry struct {
		Authority string   `json:"authority"`
		Sources   []string `json:"sources"`
	}
	for i := range om {
		if om[i].Key != cm[i].Key {
			return false
		}
		if om[i].Key != "grant" {
			if !bytes.Equal(om[i].Value, cm[i].Value) {
				return false
			}
			continue
		}
		var og, cg []entry
		if json.Unmarshal(om[i].Value, &og) != nil || json.Unmarshal(cm[i].Value, &cg) != nil {
			return false
		}
		if !reflect.DeepEqual(og, cg) {
			return false
		}
	}
	return true
}

// widestRecord is a record holding MaxHistory entries, each as wide as an
// entry gets: a dispatcher session with the longest id, every authority
// added or removed, a level move, and a reason of MaxReasonRunes characters
// that each encode as six bytes (U+2028, which JSON always escapes).
func widestRecord(t *testing.T, by Actor) Record {
	t.Helper()
	rec := goldenRecord()
	rec.Roles = []string{strings.Repeat("r", 32), strings.Repeat("s", 32)}
	reason := strings.Repeat(" ", MaxReasonRunes)
	if !ValidReason(reason) {
		t.Fatal("the widest reason isn't a valid one")
	}
	all := Authorities()
	for i := 0; i < MaxHistory+8; i++ {
		req := ChangeRequest{Reason: reason}
		if i%2 == 0 {
			req.Remove, req.Level = all, new(Supervised)
		} else {
			req.Add, req.Level = all, new(Autonomous)
		}
		if _, err := Apply(&rec, req, changeAt.Add(time.Duration(i)*time.Minute), by); err != nil {
			t.Fatalf("change %d: %v", i, err)
		}
	}
	if len(rec.Change.History) != MaxHistory || rec.Change.Dropped != 8 {
		t.Fatalf("history %d, dropped %d", len(rec.Change.History), rec.Change.Dropped)
	}
	for _, e := range rec.Change.History {
		if len(e.Added)+len(e.Removed) != len(all) || e.Level == nil || e.Reason != reason {
			t.Fatalf("an entry narrower than the widest: %+v", e)
		}
	}
	return rec
}

// widestActors are the widest changers of each kind. An evidence phrase is
// at most attribution.MaxEvidenceBytes, and JSON writes each "<" in six.
var widestActors = map[string]Actor{
	"a session":             {Kind: ActorSession, SessionID: strings.Repeat("s", MaxSessionIDLen), DispatchID: testParentID, Via: ViaCallerKey},
	"a person, no terminal": {Kind: ActorPerson, Via: ViaNoTerminal, Evidence: strings.Repeat("<", attribution.MaxEvidenceBytes)},
}

func TestTheWidestHistoryFitsTheRecordLimit(t *testing.T) {
	for name, by := range widestActors {
		t.Run(name, func(t *testing.T) { widestHistoryFits(t, by) })
	}
}

func widestHistoryFits(t *testing.T, by Actor) {
	b := marshalRecord(t, widestRecord(t, by))
	// The stored file is the document and a closing newline.
	if size := len(b) + 1; size > MaxRecordBytes {
		t.Fatalf("the widest record is %d bytes, past the %d-byte limit", size, MaxRecordBytes)
	} else {
		t.Logf("the widest record is %d of %d bytes", size, MaxRecordBytes)
	}
	got, _ := readBoth(t, b)
	if got.Change == nil || len(got.Change.History) != MaxHistory {
		t.Fatalf("read back %+v", got.Change)
	}
	if _, err := got.MarshalJSON(); err != nil {
		t.Fatal(err)
	}
}

// The tests below hold the records the pass-on right leads this build to
// write to what niwa v0.60.0, the latest release before the right, makes of
// them: a carrier reads as valid and holding nothing, so passing nothing on;
// an entry that came through the right is kept as unknown and never held;
// and v0.60.0 never holds more than this build does. Each record is built
// through this build's writers: Resolve and CapByDispatcher as dispatch
// runs them, the pass_on member as dispatch sets it, and Apply as niwa
// authority change runs it.

const (
	carrierDispatchID = "9b2e4f60-1c3d-4a5b-8e7f-0a1b2c3d4e5f"
	workerDispatchID  = "5d6e7f80-2a3b-4c5d-9e8f-1a2b3c4d5e6f"
)

// passOnPolicy lets every authority at level autonomous, with no roles and no
// root share: whatever a reader holds, it holds through the record.
func passOnPolicy() Policy {
	return currentTestPolicy(Authorities())
}

// dispatchedRecord is what dispatch writes for req under p, capped by cap,
// before the pass-on right is added: Resolve, CapByDispatcher, and the
// identity stamped on it.
func dispatchedRecord(t *testing.T, p Policy, req Request, cap *DispatcherCap, id, parent string) Record {
	t.Helper()
	rec, err := Resolve(p, req)
	if err != nil {
		t.Fatal(err)
	}
	if rec, err = CapByDispatcher(rec, req, cap); err != nil {
		t.Fatal(err)
	}
	rec.DispatchID = id
	rec.ParentDispatchSource = ParentSourceNone
	if parent != "" {
		rec.ParentDispatchID, rec.ParentDispatchSource = parent, ParentSourceCwd
		rec.ParentSessionID = "session_carrier-1"
	}
	return rec
}

// carrierRecords are a carrier of merge-pr as this build writes one: given
// the right at dispatch (the member set on the dispatched record, as
// writeDispatchPassOn sets it), and given it in place by a person through
// Apply.
func carrierRecords(t *testing.T) map[string]Record {
	t.Helper()
	p := passOnPolicy()
	atDispatch := dispatchedRecord(t, p, Request{}, nil, carrierDispatchID, "")
	atDispatch.PassOn = []PassOnEntry{{Authority: MergePR, Since: changeAt.Format(time.RFC3339)}}
	inPlace := dispatchedRecord(t, p, Request{}, nil, carrierDispatchID, "")
	if _, err := Apply(&inPlace, ChangeRequest{AddPassOn: []Authority{MergePR}}, changeAt, personAtTerminal); err != nil {
		t.Fatal(err)
	}
	return map[string]Record{"at dispatch": atDispatch, "in place": inPlace}
}

// v060Read parses b through v0.60.0, failing when it can't, when it reads
// another level, or when its marshal can't write what it read.
func v060Read(t *testing.T, b []byte) v060.Record {
	t.Helper()
	rec, err := ParseRecord(b)
	if err != nil {
		t.Fatalf("this build can't read the record: %v\n%s", err, b)
	}
	orec, err := v060.ParseRecord(b)
	if err != nil {
		t.Fatalf("v0.60.0 reads the record as %v\n%s", err, b)
	}
	if orec.Level.String() != rec.Level.String() {
		t.Fatalf("v0.60.0 reads level %s, this build %s\n%s", orec.Level, rec.Level, b)
	}
	if _, err := orec.MarshalJSON(); err != nil {
		t.Fatalf("v0.60.0 can't print the record: %v", err)
	}
	return orec
}

func v060Policy(p Policy) v060.Policy {
	op := v060.Policy{
		BaseLevel:      (*v060.Level)(p.BaseLevel),
		OverlayLevel:   (*v060.Level)(p.OverlayLevel),
		MachineLevel:   (*v060.Level)(p.MachineLevel),
		Roles:          map[string][]v060.Authority{},
		RootDeclared:   p.RootDeclared,
		RootLevel:      (*v060.Level)(p.RootLevel),
		MCPServers:     p.MCPServers,
		BaseCeiling:    v060List(p.BaseCeiling),
		OverlayCeiling: v060List(p.OverlayCeiling),
		MachineCeiling: v060List(p.MachineCeiling),
		RootGrant:      v060List(p.RootGrant),
	}
	for role, list := range p.Roles {
		op.Roles[role] = v060Authorities(list)
	}
	return op
}

func v060Authorities(list []Authority) []v060.Authority {
	out := make([]v060.Authority, 0, len(list))
	for _, a := range list {
		out = append(out, v060.Authority(a))
	}
	return out
}

func v060List(list *[]Authority) *[]v060.Authority {
	if list == nil {
		return nil
	}
	out := v060Authorities(*list)
	return &out
}

func v060Names(list []v060.Authority) []string {
	out := []string{}
	for _, a := range list {
		out = append(out, string(a))
	}
	return out
}

// v060Caps are dispatcher caps as v0.60.0 builds them, which have only Held:
// none, nothing held, and everything held, the widest a dispatcher could be.
func v060Caps() map[string]*v060.DispatcherCap {
	auto := v060.Autonomous
	return map[string]*v060.DispatcherCap{
		"no dispatcher":                nil,
		"a dispatcher holding nothing": {Level: &auto},
		"a dispatcher holding all":     {Held: v060Authorities(Authorities()), Level: &auto},
	}
}

// v060Held is every authority v0.60.0 holds for orec under p: its live read
// under each cap in v060Caps, and its record-alone fallback.
func v060Held(p Policy, orec v060.Record) map[string][]string {
	out := map[string][]string{}
	op := v060Policy(p)
	for name, cap := range v060Caps() {
		out["live, "+name] = v060Names(v060.HeldAuthorities(v060.CurrentGrant(op, orec, cap)))
	}
	out["record alone"] = v060Names(v060.RecordedHeld(op, orec))
	return out
}

func TestFrozenV060ReadsACarrierAsHoldingNothing(t *testing.T) {
	for name, rec := range carrierRecords(t) {
		t.Run(name, func(t *testing.T) {
			b := marshalRecord(t, rec)
			if !bytes.Contains(b, []byte(`"pass_on": [`)) {
				t.Fatalf("the carrier's record carries no pass_on member:\n%s", b)
			}
			orec := v060Read(t, b)
			for _, p := range []Policy{passOnPolicy(), generousPolicy()} {
				for read, held := range v060Held(p, orec) {
					if len(held) != 0 {
						t.Errorf("v0.60.0's %s read holds %v for the carrier", read, held)
					}
				}
			}
			// What v0.60.0 holds for the carrier is all it caps a child to,
			// so a child asking for merge-pr is refused: v0.60.0 reads the
			// carrier as passing nothing on.
			auto := v060.Autonomous
			cap := &v060.DispatcherCap{Held: v060.HeldAuthorities(v060.CurrentGrant(v060Policy(passOnPolicy()), orec, nil)), Level: &auto, MayDispatch: true}
			req := v060.Request{Grants: []v060.Authority{v060.MergePR}}
			resolved, err := v060.Resolve(v060Policy(passOnPolicy()), req)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := v060.CapByDispatcher(resolved, req, cap); err == nil {
				t.Error("v0.60.0 lets the carrier's child hold merge-pr")
			}
		})
	}
}

// passedRecords are the records whose merge-pr entry came through the
// right, as this build writes them, each with the cap it holds it under: a
// worker dispatched by a carrier (pass-on:dispatcher), a grandchild
// dispatched by that worker (pass-on:lineage), and a session a carrier, or
// such a worker, added merge-pr to in place.
func passedRecords(t *testing.T) []passedRecord {
	t.Helper()
	p := passOnPolicy()
	auto := Autonomous
	carrierCap := &DispatcherCap{DispatchID: carrierDispatchID, PassOn: []Authority{MergePR}, Level: &auto, MayDispatch: true}
	workerCap := &DispatcherCap{DispatchID: workerDispatchID, Held: []Authority{MergePR}, Derived: []Authority{MergePR}, Level: &auto, MayDispatch: true}
	grant := Request{Grants: []Authority{MergePR}}

	worker := dispatchedRecord(t, p, grant, carrierCap, workerDispatchID, carrierDispatchID)
	grandchild := dispatchedRecord(t, p, grant, workerCap, testDispatchID, workerDispatchID)

	addedBy := func(cap *DispatcherCap, by string) Record {
		rec := dispatchedRecord(t, p, Request{}, cap, testDispatchID, cap.DispatchID)
		share := ShareBound{Held: cap.Held, PassOn: cap.PassOn, Derived: cap.Derived, Level: auto}
		req := ChangeRequest{
			Add:        []Authority{MergePR},
			AddSources: AdditionSources([]Authority{MergePR}, share),
			Held:       HeldAuthorities(CurrentGrant(p, rec, cap)),
		}
		actor := Actor{Kind: ActorSession, SessionID: by, DispatchID: cap.DispatchID, Via: ViaCallerKey}
		if _, err := Apply(&rec, req, changeAt, actor); err != nil {
			t.Fatal(err)
		}
		return rec
	}

	return []passedRecord{
		{"a carrier's worker", worker, carrierCap, SourcePassOnDispatcher, ""},
		{"a worker's grandchild", grandchild, workerCap, SourcePassOnLineage, ""},
		{"added in place by the carrier", addedBy(carrierCap, "session_carrier-1"), carrierCap, SourcePassOnDispatcher, carrierDispatchID},
		{"added in place by a worker", addedBy(workerCap, "session_worker-1"), workerCap, SourcePassOnLineage, workerDispatchID},
	}
}

type passedRecord struct {
	name   string
	rec    Record
	cap    *DispatcherCap
	source Source
	// by is the dispatch the change history names, for one added in place.
	by string
}

func TestFrozenV060HoldsNoPassedEntry(t *testing.T) {
	for _, tc := range passedRecords(t) {
		t.Run(tc.name, func(t *testing.T) {
			want := []GrantEntry{{Authority: MergePR, Sources: []Source{tc.source}}}
			if got := tc.rec.Grant; len(got) != 1 || !reflect.DeepEqual(got[0].Authority, MergePR) || !slices.Equal(got[0].Sources, want[0].Sources) {
				t.Fatalf("this build wrote the grant %v, want merge-pr from %s alone", got, tc.source)
			}
			// This build holds it under the cap it was given by, and not on
			// its record alone.
			p := passOnPolicy()
			if got := HeldAuthorities(CurrentGrant(p, tc.rec, tc.cap)); !slices.Equal(got, []Authority{MergePR}) {
				t.Fatalf("this build holds %v under its dispatcher, want merge-pr", got)
			}
			if got := RecordedHeld(p, tc.rec); len(got) != 0 {
				t.Fatalf("this build holds %v on the record alone", got)
			}

			b := marshalRecord(t, tc.rec)
			orec := v060Read(t, b)
			for _, g := range orec.Grant {
				if g.Authority == v060.MergePR {
					t.Errorf("v0.60.0 reads merge-pr into its grant from %v", g.Sources)
				}
			}
			kept := false
			for _, g := range orec.UnknownGrant {
				if g.Authority == string(MergePR) && slices.Equal(g.Sources, []string{string(tc.source)}) {
					kept = true
				}
			}
			if !kept {
				t.Errorf("v0.60.0 doesn't keep the entry as unknown: %v", orec.UnknownGrant)
			}
			ob, err := orec.MarshalJSON()
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(ob, []byte(string(tc.source))) {
				t.Errorf("v0.60.0 drops the entry when it writes the record:\n%s", ob)
			}
			for _, q := range []Policy{p, generousPolicy()} {
				for read, held := range v060Held(q, orec) {
					if slices.Contains(held, string(MergePR)) {
						t.Errorf("v0.60.0's %s read holds merge-pr (%v)", read, held)
					}
				}
			}

			if tc.by != "" {
				if orec.Change == nil || len(orec.Change.History) != 1 {
					t.Fatalf("v0.60.0 reads the change as %+v", orec.Change)
				}
				h := orec.Change.History[0]
				if h.Unreadable || h.By.DispatchID != tc.by || !slices.Equal(v060Names(h.Added), []string{string(MergePR)}) {
					t.Errorf("v0.60.0 reads the history entry as %+v, want merge-pr added by %s", h, tc.by)
				}
			}
		})
	}
}

// An entry with the dispatch source as well as a pass-on one is held on
// both releases, through dispatch: a person added merge-pr in place to a
// worker that already held it through the right. v0.60.0 reads it as this
// build does, so it never holds more.
func TestFrozenV060HoldsADispatchAndPassOnEntryAsThisBuildDoes(t *testing.T) {
	for _, tc := range passedRecords(t)[:2] {
		t.Run(tc.name, func(t *testing.T) {
			rec := tc.rec
			// The person's change is judged live after the dispatcher lost
			// the right, so the worker holds nothing and merge-pr is an
			// addition: the dispatch source joins the passed one.
			req := ChangeRequest{Add: []Authority{MergePR}, Held: []Authority{}}
			if _, err := Apply(&rec, req, changeAt, personAtTerminal); err != nil {
				t.Fatal(err)
			}
			if len(rec.Grant) != 1 || !slices.Contains(rec.Grant[0].Sources, SourceDispatch) || !slices.Contains(rec.Grant[0].Sources, tc.source) {
				t.Fatalf("grant %v, want merge-pr from dispatch and %s", rec.Grant, tc.source)
			}
			b := marshalRecord(t, rec)
			orec := v060Read(t, b)
			p := passOnPolicy()
			auto := Autonomous
			for _, cap := range []*DispatcherCap{nil, tc.cap, {Level: &auto}, {Held: Authorities(), Level: &auto}} {
				newer := HeldAuthorities(CurrentGrant(p, rec, cap))
				var oc *v060.DispatcherCap
				if cap != nil {
					oc = &v060.DispatcherCap{Held: v060Authorities(cap.Held), Level: (*v060.Level)(cap.Level)}
				}
				older := v060Names(v060.HeldAuthorities(v060.CurrentGrant(v060Policy(p), orec, oc)))
				// Under the carrier's cap v0.60.0, which caps by Held
				// alone, is narrower; it is never wider.
				if slices.Contains(older, string(MergePR)) && !slices.Contains(newer, MergePR) {
					t.Errorf("under cap %+v v0.60.0 holds %v and this build %v", cap, older, newer)
				}
				if cap == nil && (!slices.Contains(older, string(MergePR)) || !slices.Contains(newer, MergePR)) {
					t.Errorf("with no dispatcher v0.60.0 holds %v and this build %v, want merge-pr on both", older, newer)
				}
			}
			if older := v060Names(v060.RecordedHeld(v060Policy(p), orec)); !slices.Equal(older, []string{string(MergePR)}) {
				t.Errorf("v0.60.0 holds %v on the record alone, want merge-pr", older)
			}
			if newer := RecordedHeld(p, rec); !slices.Equal(newer, []Authority{MergePR}) {
				t.Errorf("this build holds %v on the record alone, want merge-pr", newer)
			}
		})
	}
}
