// SPDX-License-Identifier: Apache-2.0
// Copyright The HeimdallOS Authors.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Recorder writes what the runner does to its standard output and, in the
// asciicast v2 format, to a recording that asciinema and agg can replay.
// Commands are shown the way an operator would type them.
type Recorder struct {
	mu    sync.Mutex
	cast  *os.File
	start time.Time
	out   io.Writer
	// hide lists strings, such as long paths, that are shortened in what is shown.
	hide []string
}

// NewRecorder creates the recording at path.
func NewRecorder(path, title string) (*Recorder, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, fmt.Errorf("cannot create the recording %s: %w", path, err)
	}

	r := &Recorder{cast: f, start: time.Now(), out: os.Stdout}

	header := map[string]any{
		"version":         2,
		"width":           160,
		"height":          48,
		"timestamp":       r.start.Unix(),
		"title":           title,
		"idle_time_limit": 2,
		"env":             map[string]string{"SHELL": "/bin/bash", "TERM": "xterm-256color"},
	}

	if err := json.NewEncoder(f).Encode(header); err != nil {
		return nil, fmt.Errorf("writing the recording header: %w", err)
	}

	return r, nil
}

// Hide shortens s to short in everything shown afterwards.
func (r *Recorder) Hide(s, short string) {
	if s == "" {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	r.hide = append(r.hide, s, short)
}

func (r *Recorder) shorten(s string) string {
	if len(r.hide) == 0 {
		return s
	}

	return strings.NewReplacer(r.hide...).Replace(s)
}

func (r *Recorder) emit(text string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	text = r.shorten(text)
	fmt.Fprint(r.out, text)

	if r.cast == nil {
		return
	}

	event := []any{time.Since(r.start).Seconds(), "o", strings.ReplaceAll(text, "\n", "\r\n")}

	_ = json.NewEncoder(r.cast).Encode(event) //nolint:errcheck
}

// Say prints a comment line, the way a presenter narrates a terminal session.
func (r *Recorder) Say(format string, args ...any) {
	r.emit("\x1b[1;34m# " + fmt.Sprintf(format, args...) + "\x1b[0m\n")
}

// Note prints a plain line of output.
func (r *Recorder) Note(format string, args ...any) {
	r.emit(fmt.Sprintf(format, args...) + "\n")
}

// Close finishes the recording.
func (r *Recorder) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.cast == nil {
		return nil
	}

	err := r.cast.Close()
	r.cast = nil

	if err != nil {
		return fmt.Errorf("closing the recording: %w", err)
	}

	return nil
}

// recorderWriter streams command output into the recording line by line.
type recorderWriter struct {
	r      *Recorder
	buf    *bytes.Buffer
	mu     sync.Mutex
	hidden bool
}

func (w *recorderWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.buf.Write(p)

	if !w.hidden {
		w.r.emit(string(p))
	}

	return len(p), nil
}

// Run shows a command, runs it and returns its combined output. The command
// is killed when ctx ends or after timeout, if timeout is not zero.
func (r *Recorder) Run(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	return r.run(ctx, timeout, false, name, args...)
}

// RunHidden is Run without showing the output of the command.
func (r *Recorder) RunHidden(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	return r.run(ctx, timeout, true, name, args...)
}

func (r *Recorder) run(ctx context.Context, timeout time.Duration, hidden bool, name string, args ...string) (string, error) {
	shown := append([]string{filepath.Base(name)}, args...)
	r.emit("\x1b[1;32m$\x1b[0m " + shellJoin(shown) + "\n")

	if timeout > 0 {
		var cancel context.CancelFunc

		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 10 * time.Second

	w := &recorderWriter{r: r, buf: &bytes.Buffer{}, hidden: hidden}
	cmd.Stdout = w
	cmd.Stderr = w

	err := cmd.Run()

	if hidden {
		r.emit(fmt.Sprintf("(%d bytes of output, not shown)\n", w.buf.Len()))
	}

	if err != nil && ctx.Err() == context.DeadlineExceeded {
		err = fmt.Errorf("%s did not finish within %s: %w", filepath.Base(name), timeout, err)
	}

	return w.buf.String(), err
}

// Quiet runs a command without showing it and returns its combined output.
func Quiet(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	if timeout > 0 {
		var cancel context.CancelFunc

		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 5 * time.Second

	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}

	return string(out), nil
}

func shellJoin(args []string) string {
	quoted := make([]string, len(args))

	for i, a := range args {
		if a == "" || strings.ContainsAny(a, " \t\"'$&|;<>*?(){}[]\\") {
			quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		} else {
			quoted[i] = a
		}
	}

	return strings.Join(quoted, " ")
}
