package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// RcloneService wraps `rclone` subprocess calls. Every command runs under a
// hard timeout so a hung remote (or a stalled rclone process) cannot wedge
// the planner tick loop or the engine probe path indefinitely — a stuck
// `rclone cat` used to block a whole channel's EPG walk, and with parallel
// channel processing (PLANNER_WORKERS) an unbounded hang would stall every
// worker that touches the bucket.
type RcloneService struct {
	// Bin overrides the rclone executable path. Empty means "rclone" on PATH.
	Bin string
}

func NewRcloneService() *RcloneService {
	return &RcloneService{}
}

func (r *RcloneService) bin() string {
	if r != nil && r.Bin != "" {
		return r.Bin
	}
	return "rclone"
}

// catTimeout bounds `rclone cat` (manifest reads: per-stream m3u8 + the ads
// pool m3u8). 30s is generous for a small text file; an unreachable remote
// fails fast instead of hanging the worker.
const catTimeout = 10 * time.Second

// copyTimeout bounds `rclone copyto` (segment downloads for probing).
const copyTimeout = 10 * time.Second

// Cat reads an M3U8 manifest from S3/MinIO via `rclone cat`. The parent
// context (if non-nil) is used as the base for the timeout so cancellation
// propagates from the calling supervisor.
func (r *RcloneService) Cat(parentCtx context.Context, remotePath string) (string, error) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(parentCtx, catTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.bin(), "cat", remotePath)
	var out bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err != nil {
		return "", fmt.Errorf("rclone cat error: %v, stderr: %s", err, stderr.String())
	}
	return out.String(), nil
}

// CopyTo downloads a `.ts` file to the local buffer directory
func (r *RcloneService) CopyTo(parentCtx context.Context, srcRemotePath, localDestPath string) error {
	ctx, cancel := context.WithTimeout(parentCtx, copyTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.bin(), "copyto", srcRemotePath, localDestPath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err != nil {
		if parentCtx.Err() != nil {
			slog.Error("rclone copyto cancelled by parent ctx", "src", srcRemotePath, "dest", localDestPath, "err", err, "parentErr", parentCtx.Err(), "cause", context.Cause(parentCtx))
		} else if ctx.Err() != nil {
			slog.Error("rclone copyto timed out", "src", srcRemotePath, "dest", localDestPath, "err", err, "ctxErr", ctx.Err())
		} else {
			slog.Error("rclone copyto error", "src", srcRemotePath, "dest", localDestPath, "err", err, "stderr", stderr.String())
		}
		return fmt.Errorf("rclone copyto error: %v, stderr: %s", err, stderr.String())
	}
	return nil
}

// listTimeout bounds directory listings. A rung can hold thousands of `.ts`
// objects, so this is more generous than the manifest read timeout.
const listTimeout = 30 * time.Second

// RemoteFile is one object returned by `rclone lsjson`.
type RemoteFile struct {
	Path  string `json:"Path"`
	Name  string `json:"Name"`
	Size  int64  `json:"Size"`
	IsDir bool   `json:"IsDir"`
}

// ListJSON lists the files directly under remoteDir via `rclone lsjson`
// (non-recursive, files only). A missing directory is an error so callers can
// distinguish "empty rung" from "rung does not exist".
func (r *RcloneService) ListJSON(parentCtx context.Context, remoteDir string) ([]RemoteFile, error) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(parentCtx, listTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, r.bin(), "lsjson", "--files-only", remoteDir)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("rclone lsjson %s: %v, stderr: %s", remoteDir, err, stderr.String())
	}
	return parseLsjson(out.Bytes())
}

// ListDirs lists the immediate subdirectories of remoteDir via
// `rclone lsf --dirs-only`. Trailing slashes are stripped.
func (r *RcloneService) ListDirs(parentCtx context.Context, remoteDir string) ([]string, error) {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(parentCtx, listTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, r.bin(), "lsf", "--dirs-only", remoteDir)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("rclone lsf --dirs-only %s: %v, stderr: %s", remoteDir, err, stderr.String())
	}

	var dirs []string
	for _, line := range strings.Split(out.String(), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		dirs = append(dirs, strings.TrimSuffix(line, "/"))
	}
	sort.Strings(dirs)
	return dirs, nil
}

func parseLsjson(data []byte) ([]RemoteFile, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	var files []RemoteFile
	if err := json.Unmarshal(data, &files); err != nil {
		return nil, fmt.Errorf("parse rclone lsjson: %w", err)
	}
	return files, nil
}
