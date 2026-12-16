package ui

import (
	"testing"

	"trex/internal/hosts"
	"trex/internal/rexapi"
)

func testSwitcher() (*switcher, *swHost, *swHost, *swHost) {
	local := &swHost{key: "local", local: true, current: true}
	studio := &swHost{key: "host:1", label: "studio", state: hosts.Up, client: &rexapi.Client{}}
	attic := &swHost{key: "host:2", label: "attic", state: hosts.Down, err: "connection refused"}
	sw := &switcher{hosts: []*swHost{local, attic, studio}, byHost: map[string][]*swSession{}}
	sw.byHost["local"] = []*swSession{{info: rexapi.SessionInfo{SessionID: "l1", Label: "work"}, host: local, current: true}}
	sw.byHost["host:1"] = []*swSession{
		{info: rexapi.SessionInfo{SessionID: "s1", Label: "build"}, host: studio},
		{info: rexapi.SessionInfo{SessionID: "s2", Label: "work"}, host: studio},
	}
	sw.rebuild()
	return sw, local, studio, attic
}

func kinds(rows []swRow) []swRowKind {
	var k []swRowKind
	for _, r := range rows {
		k = append(k, r.kind)
	}
	return k
}

func TestSwitcherGroupsByHost(t *testing.T) {
	sw, _, _, _ := testSwitcher()
	sw.filter()
	want := []swRowKind{rowHeader, rowSession, rowHeader, rowNote, rowHeader, rowSession, rowSession}
	if got := kinds(sw.rows); len(got) != len(want) {
		t.Fatalf("rows %v, want %v", got, want)
	} else {
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("rows %v, want %v", got, want)
			}
		}
	}
	if sw.rows[2].host.label != "attic" || sw.rows[4].host.label != "studio" {
		t.Fatal("hosts out of order")
	}
	// Selection skips headers and notes.
	sw.sel = 1
	if !sw.move(1) || sw.sel != 5 {
		t.Fatalf("down from local's session went to %d", sw.sel)
	}
	if !sw.move(-1) || sw.sel != 1 {
		t.Fatalf("up went to %d", sw.sel)
	}
	if sw.move(-1) {
		t.Fatal("moved onto a header")
	}
}

func TestSwitcherOffersNewSessionPerReachableHost(t *testing.T) {
	sw, local, studio, _ := testSwitcher()
	sw.query = []rune("zeta")
	sw.filter()
	var offers []*swHost
	for _, r := range sw.rows {
		if r.kind == rowNew {
			offers = append(offers, r.host)
		}
	}
	if len(offers) != 2 || offers[0] != local || offers[1] != studio {
		t.Fatalf("offers on %v", offers)
	}
	// A host that already has the name gets no offer, and the best match
	// is selected.
	sw.query = []rune("build")
	sw.filter()
	sw.selectBest()
	if s := sw.selected(); s == nil || s.info.SessionID != "s1" {
		t.Fatalf("selected %+v", s)
	}
	for _, r := range sw.rows {
		if r.kind == rowNew && r.host == studio {
			t.Fatal("offered build on studio, which has it")
		}
	}
}

func TestSwitcherWithoutHostsHasNoHeaders(t *testing.T) {
	local := &swHost{key: "local", local: true, current: true}
	sw := &switcher{hosts: []*swHost{local}, byHost: map[string][]*swSession{
		"local": {{info: rexapi.SessionInfo{SessionID: "l1", Label: "work"}, host: local}},
	}}
	sw.rebuild()
	sw.filter()
	if len(sw.rows) != 1 || sw.rows[0].kind != rowSession {
		t.Fatalf("rows %v", kinds(sw.rows))
	}
}
