package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const ensureImageDockerfile = "FROM caddy:2-builder AS builder\nRUN xcaddy build --with github.com/caddy-dns/cloudflare\n\nFROM caddy:2\nCOPY --from=builder /usr/bin/caddy /usr/bin/caddy\n"

func TestEnsureImageSkipsBuildWhenTagExists(t *testing.T) {
	server := testServer(t)
	var calls []string
	server.CommandRunner = func(ctx context.Context, name string, args ...string) (string, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		return "sha256:abc\n", nil
	}
	resp := server.Handle(context.Background(), request(t, "img", "ensure_image", EnsureImageParams{Image: "ship-caddy-dns:cloudflare-0123456789ab", Dockerfile: ensureImageDockerfile}))
	if !resp.OK {
		t.Fatalf("response = %+v", resp)
	}
	var result EnsureImageResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.Built || result.Image != "ship-caddy-dns:cloudflare-0123456789ab" {
		t.Fatalf("result = %+v", result)
	}
	if want := []string{"docker image inspect --format {{.Id}} ship-caddy-dns:cloudflare-0123456789ab"}; strings.Join(calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls = %q, want %q", calls, want)
	}
}

func TestEnsureImageBuildsMissingTag(t *testing.T) {
	server := testServer(t)
	var build []string
	var dockerfile string
	server.CommandRunner = func(ctx context.Context, name string, args ...string) (string, error) {
		if args[0] == "image" {
			return "", &CommandError{Name: name, Stderr: "Error: No such image", ExitCode: 1, Message: "docker failed: Error: No such image"}
		}
		build = args
		data, err := os.ReadFile(args[4])
		if err != nil {
			t.Fatalf("read dockerfile during build: %v", err)
		}
		dockerfile = string(data)
		return "", nil
	}
	resp := server.Handle(context.Background(), request(t, "img", "ensure_image", EnsureImageParams{Image: "ship-caddy-dns:cloudflare-0123456789ab", Dockerfile: ensureImageDockerfile}))
	if !resp.OK {
		t.Fatalf("response = %+v", resp)
	}
	var result EnsureImageResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if !result.Built {
		t.Fatalf("result = %+v", result)
	}
	if len(build) != 6 || build[0] != "build" || build[1] != "--tag" || build[2] != "ship-caddy-dns:cloudflare-0123456789ab" || build[3] != "--file" || filepath.Dir(build[4]) != build[5] {
		t.Fatalf("build args = %q", build)
	}
	if dockerfile != ensureImageDockerfile {
		t.Fatalf("dockerfile = %q", dockerfile)
	}
	if _, err := os.Stat(build[5]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("build context %s was not removed: %v", build[5], err)
	}
}

func TestEnsureImageBuildFailureReturnsOutput(t *testing.T) {
	server := testServer(t)
	server.CommandRunner = func(ctx context.Context, name string, args ...string) (string, error) {
		if args[0] == "image" {
			return "", errors.New("no such image")
		}
		return "", &CommandError{Name: name, Stderr: "go: module github.com/caddy-dns/nope: not found\n", ExitCode: 1, Message: "docker failed: module not found"}
	}
	resp := server.Handle(context.Background(), request(t, "img", "ensure_image", EnsureImageParams{Image: "ship-caddy-dns:nope-0123456789ab", Dockerfile: ensureImageDockerfile}))
	if resp.OK || resp.ErrorCode != ErrorDocker || !strings.Contains(resp.Error, `build image "ship-caddy-dns:nope-0123456789ab"`) {
		t.Fatalf("response = %+v", resp)
	}
	var result CommandResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Stderr, "caddy-dns/nope") || result.ExitCode != 1 {
		t.Fatalf("result = %+v", result)
	}
}

func TestEnsureImageRejectsInvalidParams(t *testing.T) {
	for name, params := range map[string]EnsureImageParams{
		"no image":      {Dockerfile: ensureImageDockerfile},
		"flag image":    {Image: "--help", Dockerfile: ensureImageDockerfile},
		"spaced image":  {Image: "ship caddy", Dockerfile: ensureImageDockerfile},
		"no dockerfile": {Image: "ship-caddy-dns:x"},
	} {
		t.Run(name, func(t *testing.T) {
			server := testServer(t)
			server.CommandRunner = func(ctx context.Context, name string, args ...string) (string, error) {
				t.Fatalf("ran %s %q for invalid params", name, args)
				return "", nil
			}
			resp := server.Handle(context.Background(), request(t, "img", "ensure_image", params))
			if resp.OK || resp.ErrorCode != ErrorInvalidParams {
				t.Fatalf("response = %+v", resp)
			}
		})
	}
}
