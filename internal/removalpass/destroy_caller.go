package removalpass

// InstanceVerb is a command that removes an instance, as its caller
// refusals word it: niwa <cmd> <name>, "<cmd>s nothing", "nothing was
// <past>".
type InstanceVerb struct{ Cmd, Past string }

var (
	VerbDestroy = InstanceVerb{Cmd: "destroy", Past: "destroyed"}
)
