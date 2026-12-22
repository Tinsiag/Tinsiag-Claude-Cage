package cage

import (
	"os/exec"
	"testing"
)

func TestNativeInputFocusAndDelivery(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), findPythonForTest(t), "-I", "native-ime.test.py")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("native input: %v\n%s", err, out)
	}
}
