package hosts

import (
	"testing"

	"trex/internal/rexapi"
)

func TestVisible(t *testing.T) {
	in := []rexapi.Host{
		{ID: "host:1", Label: "studio", HostID: "remote"},
		{ID: "host:2", Label: "Attic"},
		{ID: "host:3", Label: "laptop", HostID: "me"},
	}
	got := Visible(in, "me")
	if len(got) != 2 || got[0].Label != "Attic" || got[1].Label != "studio" {
		t.Fatalf("got %+v", got)
	}
	// Without a local host_id nothing can be matched, so nothing is left out.
	if got := Visible(in, ""); len(got) != 3 {
		t.Fatalf("got %d hosts", len(got))
	}
}

func TestKeyOf(t *testing.T) {
	if k := KeyOf(rexapi.Host{ID: "host:1", Label: "x"}); k != "host:1" {
		t.Fatal(k)
	}
	if k := KeyOf(rexapi.Host{Label: "Studio"}); k != "label:studio" {
		t.Fatal(k)
	}
}
