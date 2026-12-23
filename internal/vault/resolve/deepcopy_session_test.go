package resolve

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/tsukumogami/niwa/internal/config"
)

// TestResolveWorkspaceKeepsSessionPostureAndAdmission pins the report in
// niwa#426: ResolveWorkspace returns a copy of the workspace config, and that
// copy is what apply builds the instance payload from. A [session.posture] or
// [session.admission] table the copy drops reads as undeclared there, so the
// agent's own defaults apply instead of the declared posture.
func TestResolveWorkspaceKeepsSessionPostureAndAdmission(t *testing.T) {
	cfg := &config.WorkspaceConfig{}
	cfg.Session.Posture = config.SessionPostureConfig{Approvals: "never", Sandbox: "read-only"}
	cfg.Session.Admission = config.SessionAdmissionConfig{WayOut: "run niwa reap", DiskFloorGiB: 20}

	out, err := ResolveWorkspace(context.Background(), cfg, ResolveOptions{})
	if err != nil {
		t.Fatalf("ResolveWorkspace: %v", err)
	}
	if out.Session.Posture != cfg.Session.Posture {
		t.Errorf("resolved Session.Posture = %+v, want %+v", out.Session.Posture, cfg.Session.Posture)
	}
	if out.Session.Admission != cfg.Session.Admission {
		t.Errorf("resolved Session.Admission = %+v, want %+v", out.Session.Admission, cfg.Session.Admission)
	}
}

// TestDeepCopySessionCopiesEveryField guards deepCopySession the way
// TestDeepCopyRepos_CopiesEveryRepoOverrideField guards deepCopyRepos.
// deepCopySession rebuilds config.SessionConfig as a keyed literal, so a field
// added to the struct and not to the literal is lost on the resolved path only:
// it works on paths that load the config directly and silently not on `niwa
// apply`. That is how [session.posture] and [session.admission] were dropped
// (niwa#426).
//
// The test fills every exported field, all the way down, with a non-zero
// value and requires the copy to equal the input. It names no field, so a new
// one is covered the day it is added; a field of a kind fillEvery doesn't know
// fails the test rather than being skipped.
func TestDeepCopySessionCopiesEveryField(t *testing.T) {
	var in config.SessionConfig
	if err := fillEvery(reflect.ValueOf(&in).Elem(), "SessionConfig"); err != nil {
		t.Fatalf("%v. Extend fillEvery rather than skipping the field: an "+
			"unfilled field is one this guard silently stops covering.", err)
	}
	out := deepCopySession(in)
	if !reflect.DeepEqual(out, in) {
		rv, ov := reflect.ValueOf(in), reflect.ValueOf(out)
		for i := 0; i < rv.NumField(); i++ {
			if !reflect.DeepEqual(rv.Field(i).Interface(), ov.Field(i).Interface()) {
				t.Errorf("deepCopySession lost SessionConfig.%s: input %+v, copy %+v",
					rv.Type().Field(i).Name, rv.Field(i).Interface(), ov.Field(i).Interface())
			}
		}
	}
}

// fillEvery sets every exported field reachable from v to a non-zero value:
// each struct field, one element in each slice and map, and the target of each
// pointer. It returns an error naming the path to a kind it can't fill.
func fillEvery(v reflect.Value, path string) error {
	switch v.Kind() {
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(7)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(7)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(7)
	case reflect.Ptr:
		p := reflect.New(v.Type().Elem())
		if err := fillEvery(p.Elem(), path); err != nil {
			return err
		}
		v.Set(p)
	case reflect.Slice:
		s := reflect.MakeSlice(v.Type(), 1, 1)
		if err := fillEvery(s.Index(0), path+"[0]"); err != nil {
			return err
		}
		v.Set(s)
	case reflect.Map:
		k := reflect.New(v.Type().Key()).Elem()
		if err := fillEvery(k, path+"<key>"); err != nil {
			return err
		}
		e := reflect.New(v.Type().Elem()).Elem()
		if err := fillEvery(e, path+"<value>"); err != nil {
			return err
		}
		m := reflect.MakeMap(v.Type())
		m.SetMapIndex(k, e)
		v.Set(m)
	case reflect.Struct:
		// A struct with no exported field (secret.Value, which only the
		// resolver fills) stays zero: there is nothing a config file sets in
		// it, and the field beside it (MaybeSecret.Plain) is still filled.
		for i := 0; i < v.NumField(); i++ {
			f := v.Type().Field(i)
			if !f.IsExported() {
				continue
			}
			if err := fillEvery(v.Field(i), path+"."+f.Name); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("%s has type %s, which fillEvery does not know how to fill", path, v.Type())
	}
	return nil
}
