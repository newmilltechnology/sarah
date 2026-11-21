package serverwire

import (
	"testing"

	"newmill-platform/internal/build"
	"newmill-platform/internal/server"
)

// The send job is in the property build only, and does nothing without a
// database, settings and a data folder.
func TestPropertySendJob(t *testing.T) {
	for _, d := range []server.Deps{{}, {DataDir: t.TempDir()}} {
		if j := PropertySendJob(nil, d); j.Name != PropertySendJobName || j.Every < server.MinJobInterval || j.Run != nil {
			t.Errorf("job %+v", j)
		}
	}
	count := func(jobs []server.Job) int {
		n := 0
		for _, j := range jobs {
			if j.Name == PropertySendJobName {
				n++
			}
		}
		return n
	}
	if count(Jobs(nil, server.Deps{})) != 0 {
		t.Error("send job in a clinic build")
	}
	if count(Jobs(nil, server.Deps{Build: build.Property})) != 1 {
		t.Error("send job not once in a property build")
	}
}
