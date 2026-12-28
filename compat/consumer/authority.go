package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/tsukumogami/niwa"
)

// held prints what the session holds in the instance.
func (o options) held() error {
	a, err := niwa.SessionAuthority(context.Background(), o.authority, o.session, niwa.AuthorityOptions{Points: o.points})
	if err != nil {
		return err
	}
	lines := []string{
		"state " + state(a.State),
		"reason " + a.Reason,
		"dispatch " + a.DispatchID,
		"level " + a.Level,
		"permission mode " + a.PermissionMode,
		"permission mode source " + a.PermissionModeSource,
		"untold changes " + untold(a.UntoldChanges),
	}
	for _, g := range a.Grant {
		lines = append(lines, fmt.Sprintf("grant %s from %q since %s or earlier %t: %s (%s)",
			g.Authority, g.Sources, g.Since.Format(time.RFC3339), g.SinceAtOrBefore, g.Reason, g.ReasonSource))
	}
	for _, p := range a.Points {
		lines = append(lines, fmt.Sprintf("point %s %s author exclusion %t refused %t may pass on %t: %s",
			p.Point, p.Decider, p.AuthorExclusion, p.Refused, p.MayPassOn, p.Source))
	}
	if err := writeLines(o.fields, lines); err != nil {
		return err
	}
	return a.WriteJSON(os.Stdout)
}

// state is s as this program understands it.
func state(s string) string {
	switch s {
	case niwa.AuthorityBound, niwa.AuthorityRecordUnusable, niwa.AuthorityNotDispatched:
		return s
	}
	return "unknown to this program: " + s
}

// untold is the number of changes the session hasn't been told about.
func untold(n *int) string {
	if n == nil {
		return "unknown"
	}
	return fmt.Sprint(*n)
}

// launched prints the workspace's launch records as one JSON object.
func (o options) launched() error {
	l, err := niwa.ReadLaunchRecords(context.Background(), o.launches)
	if err != nil {
		return err
	}
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	return out.Encode(l)
}
