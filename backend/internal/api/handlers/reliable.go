package handlers

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os/exec"
	"time"

	"go.uber.org/zap"
)

// Keep a small prefix private until the source has delivered more than
// container headers. A retry must never append a second file to the first.
const startupBuffer = 32 << 10

type streamAttempt func(context.Context, io.Writer, int) (int64, error)

type monitoredOutput struct {
	dst       io.Writer
	timer     *time.Timer
	committed bool
	written   int64
}

func (w *monitoredOutput) Write(p []byte) (int, error) {
	w.committed = true // even a failed client write rules out a restart
	w.timer.Reset(90 * time.Second)
	n, err := w.dst.Write(p)
	w.written += int64(n)
	return n, err
}

var errMissingAudio = errors.New("missing audio track")
var errNoProgress = errors.New("media stream stalled")

func (h *VideoHandler) reliableStream(ctx context.Context, dst io.Writer, attempt streamAttempt) (int64, error) {
	return h.retryStartup(ctx, dst, attempt, 45*time.Second, 700*time.Millisecond)
}

func (h *VideoHandler) retryStartup(ctx context.Context, dst io.Writer, attempt streamAttempt, timeout, delay time.Duration) (int64, error) {
	browserAttempt, managed := ctx.Value(clientAttemptKey{}).(int)
	for i := 0; ; i++ {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		child, cancel := context.WithCancelCause(ctx)
		timer := time.AfterFunc(timeout, func() { cancel(errNoProgress) })
		output := &monitoredOutput{dst: dst, timer: timer}
		pending := bufio.NewWriterSize(output, startupBuffer)
		variant := i
		if managed {
			variant = browserAttempt % 2
		}
		n, err := attempt(child, pending, variant)
		timer.Stop()
		if cause := context.Cause(child); cause != nil {
			err = cause
		}
		cancel(nil)
		if err == nil && n == 0 {
			err = io.ErrUnexpectedEOF
		}
		if err == nil {
			err = pending.Flush()
			timer.Stop()
			return output.written, err
		}
		if sessionDenied(err.Error()) || managed || output.committed || i > 0 || ctx.Err() != nil || errors.Is(err, exec.ErrNotFound) || errors.Is(err, errMissingAudio) || errors.Is(err, errUnsupportedHLS) {
			return output.written, err
		}
		if h.logger != nil {
			h.logger.Warn("Retrying media before response", zap.Error(err))
		}
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-time.After(delay):
		}
	}
}
