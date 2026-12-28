package childproc

import (
	"context"
	"slices"
	"testing"
)

type key struct{}

func TestCommandTellsItsWatcher(t *testing.T) {
	var argv []string
	var value any
	stop := Watch(func(ctx context.Context, a []string) { argv, value = a, ctx.Value(key{}) })
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), key{}, "mark"))
	cancel()
	cmd := Command(context.WithoutCancel(ctx), "true", "a", "b")
	if !slices.Equal(argv, []string{"true", "a", "b"}) || value != "mark" {
		t.Errorf("the watcher got %q with the value %v", argv, value)
	}
	if err := cmd.Run(); err != nil {
		t.Errorf("a context without cancel ended the command: %v", err)
	}
	stop()
	argv = nil
	Command(ctx, "true")
	if argv != nil {
		t.Errorf("a stopped watcher was told of %q", argv)
	}
}
