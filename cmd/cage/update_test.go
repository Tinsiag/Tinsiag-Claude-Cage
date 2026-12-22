package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/appupdate"
)

func TestHostUpdateCheckReportsLocalRetryTime(t *testing.T) {
	cause := errors.New("更新源请求受限，请稍后重试")
	at := time.Date(2026, time.January, 10, 11, 12, 13, 0, time.UTC)
	err := hostCheckError(appupdate.State{RetryAt: at.Format(time.RFC3339)}, cause)
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), at.Local().Format(time.DateTime)) ||
		!strings.Contains(err.Error(), "https://github.com/Lee-xeo/Claude-Cage/releases") {
		t.Fatalf("missing retry time or release page: %v", err)
	}
	if got := hostCheckError(appupdate.State{}, cause); got != cause {
		t.Fatalf("unrelated failure: %v", got)
	}
}
