package flow

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jvinet/kingpin/internal/run"
)

func TestCreateShipRecordsPublish(t *testing.T) {
	base := t.TempDir()
	primary := filepath.Join(base, "repo")
	if err := os.MkdirAll(primary, 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := CreateShip(context.Background(), ShipInput{
		Root: filepath.Join(base, "runs"), Primary: primary, Base: "main",
		Publish: run.PublishBranch, PublishWhy: "origin is not on GitHub", Origin: "ssh://git@example.org/r.git",
		Local: &LocalIssue{Title: "Do X", Body: "Keep it"}, Prompts: "default", Now: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Publish != run.PublishBranch || st.PublishWhy != "origin is not on GitHub" || st.Origin != "ssh://git@example.org/r.git" {
		t.Errorf("ShipInput publish fields = %q, %q, %q", st.Publish, st.PublishWhy, st.Origin)
	}
}
