package flow

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jvinet/kingpin/internal/github"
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

// A local run records its base and why, and no origin.
func TestCreateShipRecordsLocalBase(t *testing.T) {
	base := t.TempDir()
	primary := filepath.Join(base, "repo")
	if err := os.MkdirAll(primary, 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := CreateShip(context.Background(), ShipInput{
		Root: filepath.Join(base, "runs"), Primary: primary, Base: "trunk", BaseWhy: "the branch checked out in /x",
		Publish: run.PublishLocal, PublishWhy: "this repository has no remote",
		Local: &LocalIssue{Title: "Do X", Body: "Keep it"}, Prompts: "default", Now: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Publish != run.PublishLocal || st.PublishWhy != "this repository has no remote" || st.Base != "trunk" || st.BaseWhy != "the branch checked out in /x" || st.Origin != "" {
		t.Errorf("local run fields = publish %q, why %q, base %q, base why %q, origin %q", st.Publish, st.PublishWhy, st.Base, st.BaseWhy, st.Origin)
	}
}

// CreateReview writes publish: pr in run.json, not only a field that loads
// as pr when absent.
func TestCreateReviewRecordsPublish(t *testing.T) {
	base := t.TempDir()
	primary := filepath.Join(base, "repo")
	if err := os.MkdirAll(primary, 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := CreateReview(context.Background(), ReviewInput{
		Root: filepath.Join(base, "runs"), Primary: primary, Slug: "o/r",
		PR: github.PR{
			Number: 9, URL: "https://github.com/o/r/pull/9", Title: "Fix X", Body: "Body",
			HeadRefName: "kingpin/9-fix-x", HeadRefOid: "0123456789", BaseRefName: "main",
		},
		Prompts: "default", Now: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	st, err := dir.Load()
	if err != nil {
		t.Fatal(err)
	}
	if st.Publish != run.PublishPR {
		t.Errorf("loaded Publish = %q, want %q", st.Publish, run.PublishPR)
	}
	b, err := os.ReadFile(dir.File("run.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["publish"] != run.PublishPR {
		t.Errorf("run.json publish = %v, want %q:\n%s", m["publish"], run.PublishPR, b)
	}
}
