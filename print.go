package niwa

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
)

// The types that hold the person's variables or the task print, encode and log
// without them. Every method has a value receiver, so a value passed on its own
// is covered as a pointer is, and so is one in an exported field.
//
// Some forms can't be covered. fmt prints the fields itself, and gives no
// method a say, for %p, for %w with a value that isn't an error, and for a
// value in an unexported field of another struct. A package that reads fields
// by reflection and looks for none of these methods shows everything.

const notShown = "(not shown)"

// hiddenText and hiddenVariables stand for what isn't shown, so nobody takes it
// for an empty field.
func hiddenText(s string) string {
	if s == "" {
		return ""
	}
	return notShown
}

func hiddenVariables(env []string) []string {
	if len(env) == 0 {
		return nil
	}
	return []string{fmt.Sprintf("(%d variables not shown)", len(env))}
}

// encodeWithout is v as a JSON object without the named fields.
func encodeWithout(v any, fields ...string) ([]byte, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	for _, field := range fields {
		delete(m, field)
	}
	return json.Marshal(m)
}

// The plain types are the exported ones without their methods.
type (
	plainOptions PrepareOptions
	plainRequest LaunchRequest
	plainLaunch  Launch
)

// String leaves out Task.
func (r LaunchRequest) String() string {
	r.Task = hiddenText(r.Task)
	return fmt.Sprintf("%+v", plainRequest(r))
}

// GoString is String.
func (r LaunchRequest) GoString() string { return r.String() }

// Format writes String for every verb.
func (r LaunchRequest) Format(f fmt.State, _ rune) { io.WriteString(f, r.String()) }

// LogValue is String.
func (r LaunchRequest) LogValue() slog.Value { return slog.StringValue(r.String()) }

// MarshalJSON leaves out Task.
func (r LaunchRequest) MarshalJSON() ([]byte, error) { return encodeWithout(plainRequest(r), "Task") }

// MarshalText is String, for the encoders that ask for text: encoding/xml, and
// the common ones for YAML and TOML.
func (r LaunchRequest) MarshalText() ([]byte, error) { return []byte(r.String()), nil }

// GobEncode is MarshalJSON, since encoding/gob asks for none of the others.
func (r LaunchRequest) GobEncode() ([]byte, error) { return r.MarshalJSON() }

// String leaves out Env and the task.
func (o PrepareOptions) String() string {
	o.Env = hiddenVariables(o.Env)
	return fmt.Sprintf("%+v", plainOptions(o))
}

// GoString is String.
func (o PrepareOptions) GoString() string { return o.String() }

// Format writes String for every verb.
func (o PrepareOptions) Format(f fmt.State, _ rune) { io.WriteString(f, o.String()) }

// LogValue is String.
func (o PrepareOptions) LogValue() slog.Value { return slog.StringValue(o.String()) }

// MarshalJSON leaves out Env and the task.
func (o PrepareOptions) MarshalJSON() ([]byte, error) { return encodeWithout(plainOptions(o), "Env") }

// MarshalText is String, for the encoders that ask for text: encoding/xml, and
// the common ones for YAML and TOML.
func (o PrepareOptions) MarshalText() ([]byte, error) { return []byte(o.String()), nil }

// GobEncode is MarshalJSON, since encoding/gob asks for none of the others.
func (o PrepareOptions) GobEncode() ([]byte, error) { return o.MarshalJSON() }

// String leaves out Env and FirstMessage.
func (l Launch) String() string {
	l.Env = hiddenVariables(l.Env)
	l.FirstMessage = hiddenText(l.FirstMessage)
	l.composed = nil // an address, and nobody else's business
	return strings.TrimSuffix(fmt.Sprintf("%+v", plainLaunch(l)), " composed:<nil>}") + "}"
}

// GoString is String.
func (l Launch) GoString() string { return l.String() }

// Format writes String for every verb.
func (l Launch) Format(f fmt.State, _ rune) { io.WriteString(f, l.String()) }

// LogValue is String.
func (l Launch) LogValue() slog.Value { return slog.StringValue(l.String()) }

// MarshalJSON leaves out Env and FirstMessage.
func (l Launch) MarshalJSON() ([]byte, error) {
	return encodeWithout(plainLaunch(l), "Env", "FirstMessage")
}

// MarshalText is String, for the encoders that ask for text: encoding/xml, and
// the common ones for YAML and TOML.
func (l Launch) MarshalText() ([]byte, error) { return []byte(l.String()), nil }

// GobEncode is MarshalJSON, since encoding/gob asks for none of the others.
func (l Launch) GobEncode() ([]byte, error) { return l.MarshalJSON() }
