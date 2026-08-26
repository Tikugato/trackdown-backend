package media

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
)

const errorTail = 400

func Run(ctx context.Context, args ...string) error {
	command := exec.CommandContext(ctx, "ffmpeg", args...)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		return failed(err, stderr)
	}
	return nil
}

func Pipe(ctx context.Context, input []byte, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, "ffmpeg", args...)
	if input != nil {
		command.Stdin = bytes.NewReader(input)
	}
	var out, stderr bytes.Buffer
	command.Stdout = &out
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		return nil, failed(err, stderr)
	}
	if out.Len() == 0 {
		return nil, fmt.Errorf("ffmpeg produced no bytes: %s", tail(stderr.String()))
	}
	return out.Bytes(), nil
}

func failed(err error, stderr bytes.Buffer) error {
	return fmt.Errorf("ffmpeg: %w: %s", err, tail(stderr.String()))
}

func tail(output string) string {
	if len(output) <= errorTail {
		return output
	}
	return output[len(output)-errorTail:]
}
