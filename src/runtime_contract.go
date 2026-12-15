package gitmasteractions

import (
	"context"
	"io"
)

// Runtime is the sole VM boundary used by library, CLI and GitMaster.
type Runtime interface {
    Profile(name string) error
    Start(ctx context.Context, name string, progress func(stage,message string)) (string,error)
    Deploy(ctx context.Context, id, source, script string, output io.Writer) error
    Command(ctx context.Context, id, dir, script string, output io.Writer) (int,error)
    Stop(ctx context.Context, id string) error
    Workspace() string
}
