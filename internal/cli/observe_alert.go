package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/tsukumogami/niwa/internal/observe"
	"github.com/tsukumogami/niwa/internal/observe/ntfy"
)

func init() {
	observeCmd.AddCommand(observeAlertCmd)
	observeAlertCmd.AddCommand(observeAlertSetCmd)
	observeAlertCmd.AddCommand(observeAlertTestCmd)
	observeAlertCmd.AddCommand(observeAlertRemoveCmd)
	observeAlertSetCmd.Flags().BoolVar(&observeAlertInclude, "include-text", false,
		"send the session's label and what it waits on (cleaned, redacted and cut)")
	observeAlertSetCmd.Flags().BoolVar(&observeAlertWithhold, "withhold-text", false,
		"send only the session's short id, the host and the kind of wait")
	observeAlertSetCmd.Flags().IntVar(&observeAlertPriority, "priority", 0,
		"the ntfy priority, 1 (min) to 5 (max); the server's default when not given")
}

var (
	observeAlertInclude  bool
	observeAlertWithhold bool
	observeAlertPriority int
)

// alertStdinMax bounds what alert set reads from standard input: a topic URL
// and an optional token line.
const alertStdinMax = 8 << 10

var observeAlertCmd = &cobra.Command{
	Use:   "alert",
	Short: "Set where the session watcher alerts a person",
	Long: `Set where the session watcher alerts a person.

With a route set, the session watcher reads every live session the runner's
session listing shows, dispatched or not, and sends an ntfy message when one
waits on a permission prompt or a question dialog. Alerts only tell: they
carry no link and no action, and nothing in them approves or answers a
session.`,
}

var observeAlertSetCmd = &cobra.Command{
	Use:   "set (--include-text | --withhold-text) [--priority N] < route",
	Short: "Set the ntfy topic the session watcher alerts",
	Long: `Set the ntfy topic the session watcher alerts.

The topic URL is read from standard input, never from the command line,
since anyone who knows it can read the topic: the first line is the URL, an
https URL with no user, query or fragment, and an optional second line is an
access token. Choose exactly one of --include-text, which sends the
session's label and what it waits on after cleaning, redacting and cutting
it, and --withhold-text, which sends only the short session id, the host
and the kind of wait.

The route is kept in ~/.niwa/observer/watched/alert-route, readable by you
only. The certificate and proxy settings of this shell (SSL_CERT_FILE,
SSL_CERT_DIR, HTTPS_PROXY and NO_PROXY) are copied into it, so the session
watcher reaches the server the way this shell would; run set again after
changing them. A watcher is started when none is running. set never prints
the URL or the token.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := observeHome()
		if err != nil {
			return err
		}
		if observeAlertInclude == observeAlertWithhold {
			return errors.New("no route set: choose whether alerts carry the session's text, with exactly one of --include-text or --withhold-text")
		}
		if observeAlertPriority < 0 || observeAlertPriority > 5 || (cmd.Flags().Changed("priority") && observeAlertPriority == 0) {
			return errors.New("no route set: --priority is 1 to 5")
		}
		url, token, err := readAlertInput(cmd.InOrStdin())
		if err != nil {
			return fmt.Errorf("no route set: %w", err)
		}
		r := observe.AlertRoute{
			Kind:         observe.AlertKindNtfy,
			URL:          url,
			Token:        token,
			WithholdText: observeAlertWithhold,
			Priority:     observeAlertPriority,
		}
		if err := alertTransportFromEnv(&r, os.Getenv); err != nil {
			return fmt.Errorf("no route set: %w", err)
		}
		if err := observe.WriteAlertRoute(home, r); err != nil {
			return fmt.Errorf("no route set: %w", err)
		}
		text := "with the session's text"
		if r.WithholdText {
			text = "with the session's text withheld"
		}
		fmt.Fprintf(cmd.OutOrStdout(), "alert route set (ntfy, %s)\n", text)
		if r.Token == "" {
			fmt.Fprintln(cmd.ErrOrStderr(), "niwa: the route has no access token: anyone who learns the topic URL can read its alerts")
		}
		watcher, err := ensureWatcher(home)
		if err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "%s%v\n", observerNotStartedLine, err)
		}
		sayFolders(cmd.ErrOrStderr(), home, watcher, foldersEachTime)
		return nil
	},
}

var observeAlertTestCmd = &cobra.Command{
	Use:   "test",
	Short: "Send one test alert over the route",
	Long: `Send one test alert over the route.

test sends one message through the same sender the session watcher uses,
with the route's certificate and proxy settings, and prints delivered, or
what went wrong: unreachable (no answer could be had), refused (the server
answered with an error or a redirect), timed-out, or credential-missing
(no route is set, or its file can't be read). It exits non-zero on
anything but delivered, and never prints the URL or the token.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := observeHome()
		if err != nil {
			return err
		}
		host, _ := os.Hostname()
		if host == "" {
			host = "this host"
		}
		parent := cmd.Context()
		if parent == nil {
			parent = context.Background()
		}
		ctx, cancel := context.WithTimeout(parent, observe.AlertSendMax)
		defer cancel()
		fault := observerSend(home)(ctx, observe.Alert{
			Title: "niwa: test alert from " + host,
			Body:  "A test alert from niwa observe alert test on " + host + ". The route works.",
			Kind:  observe.AlertTest,
			// A test alert carries no session text.
			Withheld: true,
		})
		if fault != observe.FaultNone {
			return fmt.Errorf("the test alert wasn't delivered: %s", fault)
		}
		fmt.Fprintln(cmd.OutOrStdout(), "delivered")
		return nil
	},
}

var observeAlertRemoveCmd = &cobra.Command{
	Use:   "remove",
	Short: "Remove the alert route",
	Long: `Remove the alert route.

remove deletes the route file. The session watcher reads no more sessions
niwa didn't dispatch and sends nothing more; it exits after its next pass
if no dispatched session is left to watch. The running watcher isn't
restarted. Removing a route that isn't set is not an error.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		home, err := observeHome()
		if err != nil {
			return err
		}
		had := observe.AlertRouteConfigured(home)
		if err := observe.RemoveAlertRoute(home); err != nil {
			return err
		}
		if had {
			fmt.Fprintln(cmd.OutOrStdout(), "alert route removed")
		} else {
			fmt.Fprintln(cmd.OutOrStdout(), "no alert route was set")
		}
		return nil
	},
}

// readAlertInput reads the topic URL and the optional token from r: one per
// line, surrounding space trimmed, nothing after the second line.
func readAlertInput(r io.Reader) (url, token string, err error) {
	data, err := io.ReadAll(io.LimitReader(r, alertStdinMax+1))
	if err != nil {
		return "", "", errors.New("standard input couldn't be read")
	}
	if len(data) > alertStdinMax {
		return "", "", errors.New("standard input is longer than a topic URL and a token")
	}
	var lines []string
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" {
			lines = append(lines, line)
		}
	}
	switch len(lines) {
	case 0:
		return "", "", errors.New("standard input holds no topic URL")
	case 1:
		return lines[0], "", nil
	case 2:
		if strings.ContainsAny(lines[1], " \t") {
			return "", "", errors.New("the access token holds a space")
		}
		return lines[0], lines[1], nil
	}
	return "", "", errors.New("standard input holds more than a topic URL and a token")
}

// alertTransportFromEnv copies the shell's certificate and proxy settings
// into r, as Go reads them: SSL_CERT_FILE, SSL_CERT_DIR, and HTTPS_PROXY and
// NO_PROXY in either case, the upper-case name first. Relative certificate
// paths are made absolute.
func alertTransportFromEnv(r *observe.AlertRoute, getenv func(string) string) error {
	either := func(name string) string {
		if v := getenv(name); v != "" {
			return v
		}
		return getenv(strings.ToLower(name))
	}
	if v := getenv("SSL_CERT_FILE"); v != "" {
		p, err := filepath.Abs(v)
		if err != nil {
			return errors.New("SSL_CERT_FILE can't be made absolute")
		}
		r.CAFile = p
	}
	if v := getenv("SSL_CERT_DIR"); v != "" {
		var dirs []string
		for _, d := range filepath.SplitList(v) {
			if d == "" {
				continue
			}
			p, err := filepath.Abs(d)
			if err != nil {
				return errors.New("SSL_CERT_DIR can't be made absolute")
			}
			dirs = append(dirs, p)
		}
		r.CADir = strings.Join(dirs, string(filepath.ListSeparator))
	}
	r.HTTPSProxy = either("HTTPS_PROXY")
	r.NoProxy = either("NO_PROXY")
	return nil
}

// observerSend is the watcher's Send: it reads the route at each send, so a
// route set or removed reaches a running watcher at its next send, and
// reduces the outcome to a Fault.
func observerSend(home string) func(ctx context.Context, a observe.Alert) observe.Fault {
	return func(ctx context.Context, a observe.Alert) observe.Fault {
		r, err := observe.ReadAlertRoute(home)
		if err != nil {
			return observe.FaultCredentialMissing
		}
		// The watcher built a from the route as it read it before the
		// sends; a route set to withhold since then refuses text built
		// under the old one.
		if r.WithholdText && !a.Withheld {
			return observe.FaultRouteChanged
		}
		return sendAlert(ctx, r, a)
	}
}

// sendAlert sends a over r.
func sendAlert(ctx context.Context, r observe.AlertRoute, a observe.Alert) observe.Fault {
	out := ntfy.Send(ctx, ntfy.Route{
		URL:        r.URL,
		Token:      r.Token,
		Priority:   r.Priority,
		CAFile:     r.CAFile,
		CADir:      r.CADir,
		HTTPSProxy: r.HTTPSProxy,
		NoProxy:    r.NoProxy,
	}, ntfy.Message{Title: a.Title, Body: a.Body})
	switch out {
	case ntfy.Delivered:
		return observe.FaultNone
	case ntfy.Refused:
		return observe.FaultRefused
	case ntfy.TimedOut:
		return observe.FaultTimedOut
	}
	return observe.FaultUnreachable
}
