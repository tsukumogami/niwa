package launchreg

// StepNames are the writes of Register, in order.
func StepNames() []string {
	var names []string
	for _, s := range steps {
		names = append(names, string(s))
	}
	return names
}

// SetAfterStep calls hook after each write of Register.
func SetAfterStep(hook func(step string)) (restore func()) {
	old := aroundStep
	aroundStep = func(s step, done bool) error {
		if done {
			hook(string(s))
		}
		return nil
	}
	return func() { aroundStep = old }
}
