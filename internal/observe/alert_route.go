package observe

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	"github.com/tsukumogami/niwa/internal/hostdir"
)

// The alert route is the one file that turns alerting on for a host:
// ~/.niwa/observer/watched/alert-route, 0600. `niwa observe alert set` writes
// it and `alert remove` deletes it. Its name sits in the watched directory so
// the restart check's one directory read sees it (HasMarkers), and it has no
// .json suffix so ReadMarkers never takes it for a marker.
//
// Its topic URL is a secret: on a public ntfy server anyone holding it can
// read the alerts. Nothing here prints it, and no error names it.

// AlertRouteSchema is the schema every route file carries.
const AlertRouteSchema = "niwa.observe.alert-route/v1"

// AlertKindNtfy is the one route kind: an HTTPS POST to an ntfy topic.
const AlertKindNtfy = "ntfy"

// alertRouteMax bounds a route file read. A real one is a few hundred bytes.
const alertRouteMax = 16 << 10

// AlertRoute is the route file's content. URL is the ntfy topic URL and
// Token an optional access token. WithholdText sends alerts with no text the
// session wrote. Priority is the ntfy priority, 1 to 5, or 0 for the
// server's default. CAFile and CADir name extra trusted certificates, and
// HTTPSProxy and NoProxy the proxy, copied from the environment of the
// command that set the route: the watcher's own environment never carries
// them, so the sender takes them from here.
type AlertRoute struct {
	Schema       string `json:"schema"`
	Kind         string `json:"kind"`
	URL          string `json:"url"`
	Token        string `json:"token,omitempty"`
	WithholdText bool   `json:"withhold_text"`
	Priority     int    `json:"priority,omitempty"`
	CAFile       string `json:"ca_file,omitempty"`
	CADir        string `json:"ca_dir,omitempty"`
	HTTPSProxy   string `json:"https_proxy,omitempty"`
	NoProxy      string `json:"no_proxy,omitempty"`
}

// Validate refuses a route niwa won't send to. Its messages name the field
// at fault and never quote a value, since the URL, the token and a proxy URL
// can all hold secrets.
func (r AlertRoute) Validate() error {
	if r.Kind != AlertKindNtfy {
		return errors.New("its kind is not ntfy")
	}
	if err := CheckTopicURL(r.URL); err != nil {
		return err
	}
	if r.Priority < 0 || r.Priority > 5 {
		return errors.New("its priority is not between 1 and 5")
	}
	for _, p := range []struct{ name, value string }{{"certificate file", r.CAFile}, {"certificate directory", r.CADir}} {
		if p.value != "" && (!filepath.IsAbs(p.value) || filepath.Clean(p.value) != p.value) {
			return fmt.Errorf("its %s is not an absolute, clean path", p.name)
		}
	}
	if r.HTTPSProxy != "" {
		if _, err := parseProxyURL(r.HTTPSProxy); err != nil {
			return err
		}
	}
	return nil
}

// CheckTopicURL refuses a topic URL that isn't an https URL with a host and
// a topic path. Its messages never quote the URL.
func CheckTopicURL(raw string) error {
	if raw == "" {
		return errors.New("no topic URL was given")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("the topic URL doesn't parse")
	}
	if u.Scheme != "https" {
		return errors.New("the topic URL is not an https URL")
	}
	if u.Host == "" || u.Hostname() == "" {
		return errors.New("the topic URL names no server")
	}
	if u.User != nil {
		return errors.New("the topic URL carries a user name or password; give a token instead")
	}
	if u.Path == "" || u.Path == "/" {
		return errors.New("the topic URL names no topic")
	}
	if u.Fragment != "" || u.RawQuery != "" {
		return errors.New("the topic URL has a query or fragment")
	}
	return nil
}

// parseProxyURL reads a proxy setting the way Go's own proxy reader does: a
// bare host:port means http://host:port. Its messages never quote the value,
// which can hold a password.
func parseProxyURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		if u2, err2 := url.Parse("http://" + raw); err2 == nil && u2.Host != "" {
			return u2, nil
		}
		return nil, errors.New("its proxy setting doesn't parse")
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
		return u, nil
	}
	return nil, errors.New("its proxy setting has a scheme Go can't use")
}

// AlertRouteConfigured reports whether a route file is there, by name alone,
// the same test HasMarkers makes: a file the watcher won't trust still turns
// on reading the sessions niwa didn't dispatch, and each send then reports
// the route as missing.
func AlertRouteConfigured(home string) bool {
	_, err := os.Lstat(hostdir.ObserverAlertRoutePath(home))
	return err == nil
}

// ReadAlertRoute reads home's route file, which must be a private regular
// file of the user's, not a symlink, within alertRouteMax, carrying the
// schema and a route Validate accepts. A missing file is an error matching
// os.ErrNotExist.
func ReadAlertRoute(home string) (AlertRoute, error) {
	path := hostdir.ObserverAlertRoutePath(home)
	if _, err := os.Lstat(path); err != nil {
		return AlertRoute{}, fmt.Errorf("the alert route isn't there: %w", err)
	}
	data, err := readPrivateFile(path, alertRouteMax)
	if err != nil {
		return AlertRoute{}, fmt.Errorf("the alert route %s: %w", path, err)
	}
	var r AlertRoute
	if err := json.Unmarshal(data, &r); err != nil {
		return AlertRoute{}, fmt.Errorf("the alert route %s doesn't parse", path)
	}
	if r.Schema != AlertRouteSchema {
		return AlertRoute{}, fmt.Errorf("the alert route %s has another schema", path)
	}
	if err := r.Validate(); err != nil {
		return AlertRoute{}, fmt.Errorf("the alert route %s: %w", path, err)
	}
	return r, nil
}

// WriteAlertRoute writes home's route file 0600, beside its final name under
// a dot name (never counted as a marker or a route) and renamed into place,
// so the watcher never reads half a route.
func WriteAlertRoute(home string, r AlertRoute) error {
	r.Schema = AlertRouteSchema
	if err := r.Validate(); err != nil {
		return fmt.Errorf("not writing the alert route: %w", err)
	}
	if err := hostdir.EnsureObserverTree(home); err != nil {
		return err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := writePrivateFile(hostdir.ObserverWatchedDir(home), hostdir.ObserverAlertRoutePath(home), data); err != nil {
		return fmt.Errorf("writing the alert route: %w", err)
	}
	return nil
}

// RemoveAlertRoute removes home's route file; one already gone is no error.
func RemoveAlertRoute(home string) error {
	if err := os.Remove(hostdir.ObserverAlertRoutePath(home)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("removing the alert route: %w", err)
	}
	return nil
}
