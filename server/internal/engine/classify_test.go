package engine

import (
	"errors"
	"testing"

	"easyzip/internal/apperr"
)

func codeOf(err error) apperr.Code {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

func TestClassifyEngine(t *testing.T) {
	cases := []struct {
		name     string
		res      runResult
		password string
		archive  string
		want     apperr.Code
	}{
		{"cancel", runResult{cancelled: true}, "", "a.7z", apperr.CodeJobCancelled},
		{"timeout", runResult{timedOut: true}, "", "a.7z", apperr.CodeEngineFailed},
		{"need password", runResult{exitCode: 2, stderr: "Enter password (will not be echoed):"}, "", "a.7z", apperr.CodePasswordRequired},
		{"wrong password", runResult{exitCode: 2, stderr: "ERROR: Wrong password"}, "pw", "a.7z", apperr.CodePasswordWrong},
		{"data error with password", runResult{exitCode: 2, stderr: "ERROR: Data Error in encrypted file. Wrong password?"}, "pw", "a.7z", apperr.CodePasswordWrong},
		{"data error without password", runResult{exitCode: 2, stderr: "ERROR: CRC failed in x"}, "", "a.7z", apperr.CodeArchiveCorrupt},
		{"missing volume", runResult{exitCode: 2, stderr: "ERROR: Cannot find volume"}, "", "a.7z.002", apperr.CodeMissingVolume},
		{"truncated volume", runResult{exitCode: 2, stderr: "Unexpected end of archive"}, "", "a.7z.001", apperr.CodeMissingVolume},
		{"password before unsupported", runResult{exitCode: 2, stderr: "Enter password (will not be echoed):\nUnsupported Method"}, "", "a.7z", apperr.CodePasswordRequired},
		{"unsupported", runResult{exitCode: 2, stderr: "ERROR: Unsupported Method"}, "", "a.7z", apperr.CodeUnsupportedFormat},
		{"corrupt", runResult{exitCode: 2, stderr: "Can not open the file as archive"}, "", "a.7z", apperr.CodeArchiveCorrupt},
		{"permission", runResult{exitCode: 2, stderr: "Permission denied"}, "", "a.7z", apperr.CodeACLDenied},
		{"disk full", runResult{exitCode: 2, stderr: "No space left on device"}, "", "a.7z", apperr.CodeDiskFull},
		{"unknown", runResult{exitCode: 2, stderr: "something odd"}, "", "a.7z", apperr.CodeEngineFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := classifyEngine(tc.res, tc.password, tc.archive)
			if got := codeOf(err); got != tc.want {
				t.Fatalf("got code %q (%v), want %q", got, err, tc.want)
			}
		})
	}
}

func TestCanFallback(t *testing.T) {
	for _, err := range []error{
		apperrPasswordRequired(),
		apperrPasswordWrong(1),
		apperrCancelled(),
		apperrDiskFull(),
		apperrDestNotWritable(),
		apperrMissingVolume(),
	} {
		if canFallback(err) {
			t.Fatalf("must not fallback on %v", err)
		}
	}
	if !canFallback(apperrCorrupt()) {
		t.Fatal("corrupt should still allow another engine to try")
	}
}
