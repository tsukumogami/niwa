package niwa

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
)

// The types that hold the person's variables or the task print, encode and log
// without them. Every method has a value receiver, so a value passed on its own
// is covered as a pointer is.
//
// Two forms can't be: fmt prints a struct's fields itself for %p, and for %w
// with a value that isn't an error, and gives no method a say. go vet refuses
// both.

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
	for _, f := range fields {
		delete(m, f)
	}
	return json.Marshal(m)
}

// The plain types are the exported ones without their methods.
type (
	plainOptions      PrepareOptions
	plainRequest      LaunchRequest
	plainInstance     PreparedInstance
	plainRegistration Registration
	plainLaunch       Launch
	plainResume       ResumeOptions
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

// MarshalJSON leaves out Task.
func (r LaunchRequest) MarshalJSON() ([]byte, error) { return encodeWithout(plainRequest(r), "Task") }

// LogValue is String.
func (r LaunchRequest) LogValue() slog.Value { return slog.StringValue(r.String()) }

// String leaves out Env and the task.
func (o PrepareOptions) String() string {
	o.Env = hiddenVariables(o.Env)
	return fmt.Sprintf("%+v", plainOptions(o))
}

// GoString is String.
func (o PrepareOptions) GoString() string { return o.String() }

// Format writes String for every verb.
func (o PrepareOptions) Format(f fmt.State, _ rune) { io.WriteString(f, o.String()) }

// MarshalJSON leaves out Env and the task.
func (o PrepareOptions) MarshalJSON() ([]byte, error) { return encodeWithout(plainOptions(o), "Env") }

// LogValue is String.
func (o PrepareOptions) LogValue() slog.Value { return slog.StringValue(o.String()) }

// String leaves out what the instance keeps for the later calls.
func (i PreparedInstance) String() string {
	i.made = nil
	return fmt.Sprintf("%+v", plainInstance(i))
}

// GoString is String.
func (i PreparedInstance) GoString() string { return i.String() }

// Format writes String for every verb.
func (i PreparedInstance) Format(f fmt.State, _ rune) { io.WriteString(f, i.String()) }

// MarshalJSON leaves out what the instance keeps for the later calls.
func (i PreparedInstance) MarshalJSON() ([]byte, error) { return json.Marshal(plainInstance(i)) }

// LogValue is String.
func (i PreparedInstance) LogValue() slog.Value { return slog.StringValue(i.String()) }

// String leaves out what the registration keeps for ComposeLaunch.
func (r Registration) String() string {
	r.made = nil
	return fmt.Sprintf("%+v", plainRegistration(r))
}

// GoString is String.
func (r Registration) GoString() string { return r.String() }

// Format writes String for every verb.
func (r Registration) Format(f fmt.State, _ rune) { io.WriteString(f, r.String()) }

// MarshalJSON leaves out what the registration keeps for ComposeLaunch.
func (r Registration) MarshalJSON() ([]byte, error) { return json.Marshal(plainRegistration(r)) }

// LogValue is String.
func (r Registration) LogValue() slog.Value { return slog.StringValue(r.String()) }

// String leaves out Env and FirstMessage.
func (l Launch) String() string {
	l.made = nil
	l.Env = hiddenVariables(l.Env)
	l.FirstMessage = hiddenText(l.FirstMessage)
	return fmt.Sprintf("%+v", plainLaunch(l))
}

// GoString is String.
func (l Launch) GoString() string { return l.String() }

// Format writes String for every verb.
func (l Launch) Format(f fmt.State, _ rune) { io.WriteString(f, l.String()) }

// MarshalJSON leaves out Env and FirstMessage.
func (l Launch) MarshalJSON() ([]byte, error) {
	return encodeWithout(plainLaunch(l), "Env", "FirstMessage")
}

// LogValue is String.
func (l Launch) LogValue() slog.Value { return slog.StringValue(l.String()) }

// String leaves out Env and Task.
func (o ResumeOptions) String() string {
	o.Env = hiddenVariables(o.Env)
	o.Task = hiddenText(o.Task)
	return fmt.Sprintf("%+v", plainResume(o))
}

// GoString is String.
func (o ResumeOptions) GoString() string { return o.String() }

// Format writes String for every verb.
func (o ResumeOptions) Format(f fmt.State, _ rune) { io.WriteString(f, o.String()) }

// MarshalJSON leaves out Env and Task.
func (o ResumeOptions) MarshalJSON() ([]byte, error) {
	return encodeWithout(plainResume(o), "Env", "Task")
}

// LogValue is String.
func (o ResumeOptions) LogValue() slog.Value { return slog.StringValue(o.String()) }
