package trafficmcp

import (
	"compress/gzip"
	"fmt"
	"os"
	"strings"
	"testing"

	"traffic-studio/internal/editor"
	"traffic-studio/internal/importer"
	"traffic-studio/internal/model"
	"traffic-studio/internal/sumonet"
)

var za = model.Profiles["za"].Timing

// albion returns Main Road / Albion Springs from the Rondebosch fixture:
// four approaches, groups A-D and stages S1-S4.
func albion(t *testing.T) (*sumonet.Network, model.Intersection, []editor.Approach) {
	t.Helper()
	f, err := os.Open("../../testdata/networks/rondebosch/network.net.xml.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, _ := gzip.NewReader(f)
	net, err := sumonet.Read(gz)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range importer.BuildIntersections(net) {
		if in.Name == "Main Road / Albion Springs" {
			return net, in, editor.Approaches(net, &in)
		}
	}
	t.Fatal("Main Road / Albion Springs not in the fixture")
	return nil, model.Intersection{}, nil
}

func links(in model.Intersection, group string) []int {
	for _, g := range in.SignalGroups {
		if g.ID == group {
			return g.Links
		}
	}
	return nil
}

func valid(t *testing.T, net *sumonet.Network, in model.Intersection) {
	t.Helper()
	editor.GreenStates(net, &in, true)
	if p := editor.Validate(net, &in, za); len(p) > 0 {
		t.Fatalf("invalid: %v", p)
	}
}

func TestSetupRenamesGroupsAndStages(t *testing.T) {
	net, in, aps := albion(t)
	in.Intergreens = map[string]map[string]float64{"A": {"C": 6}}
	in.Transitions = map[string][]string{"S1": {"S2", "S3"}, "S2": {"S3"}, "S3": {"S4", "S1"}, "S4": {"S1"}}
	b, err := buildSetup(in, aps, AgencySignalSetup{
		SignalGroups: []AgencyGroup{{ID: "1", Existing: "C", Name: "Main Rd ahead"}, {ID: "2", Existing: "D"}, {ID: "3", Existing: "A"}, {ID: "4", Existing: "B", MinGreenS: ptr(7)}},
		Stages:       []AgencyStage{{ID: "A", Existing: "S1"}, {ID: "B", Existing: "S2", MaxGreenS: ptr(20)}, {ID: "C", Existing: "S3"}, {ID: "D", Existing: "S4"}},
		Timing:       &AgencyTiming{AmberS: ptr(4), AllRedS: ptr(2)},
	}, za)
	if err != nil {
		t.Fatal(err)
	}
	out := b.Edit
	if fmt.Sprint(links(out, "1")) != fmt.Sprint(links(in, "C")) || out.SignalGroups[0].Name != "Main Rd ahead" || out.SignalGroups[1].Name != in.SignalGroups[3].Name {
		t.Fatalf("groups: %+v", out.SignalGroups)
	}
	if out.SignalGroups[3].MinGreenS != 7 || out.Stages[1].MaxGreenS != 20 || strings.Join(out.Stages[0].Groups, ",") != "1,2" {
		t.Fatalf("values: %+v %+v", out.SignalGroups[3], out.Stages)
	}
	if out.Intergreens["3"]["1"] != 6 || strings.Join(out.Transitions["A"], ",") != "B,C" {
		t.Fatalf("intergreens %v transitions %v", out.Intergreens, out.Transitions)
	}
	if out.Plans[0].Stages[0].Stage != "A" || out.Schedule[0].Plan != in.Plans[0].ID || out.Timing.AllRedMinS != 2 {
		t.Fatalf("plans %+v schedule %+v timing %+v", out.Plans, out.Schedule, out.Timing)
	}
	valid(t, net, out)
}

func TestSetupBuildsGroupsFromMovements(t *testing.T) {
	net, in, aps := albion(t)
	setup := AgencySignalSetup{
		SignalGroups: []AgencyGroup{
			{ID: "MR", Movements: []MovementRef{{Approach: ApproachRef{Street: "Main Rd", Bound: "NB"}, Turns: []string{"through"}}, {Approach: ApproachRef{Street: "Main Rd", From: "north"}, Turns: []string{"left", "through"}}}},
			{ID: "MRR", Movements: []MovementRef{{Approach: ApproachRef{Street: "main road", Bound: "northbound"}, Turns: []string{"right"}}, {Approach: ApproachRef{Street: "Main Road", Bound: "SB"}, Turns: []string{"right"}}}},
			{ID: "SR", Name: "Side roads", Movements: []MovementRef{{Approach: ApproachRef{Street: "Albion Springs"}}, {Approach: ApproachRef{Street: "Klipper Rd"}}}},
		},
		Stages: []AgencyStage{{ID: "1", Groups: []string{"MR", "MRR"}}, {ID: "2", Groups: []string{"MRR"}}, {ID: "3", Groups: []string{"Side roads"}}},
	}
	b, err := buildSetup(in, aps, setup, za)
	if err != nil {
		t.Fatal(err)
	}
	out := b.Edit
	want := map[string][]int{"MR": {3, 4, 5, 10, 11}, "MRR": {6, 12}, "SR": {0, 1, 2, 7, 8, 9}}
	for g, l := range want {
		if got := links(out, g); fmt.Sprint(got) != fmt.Sprint(l) {
			t.Errorf("group %s: %v, want %v", g, got, l)
		}
	}
	if len(out.Plans) != 1 || out.Plans[0].ID != "P1" || len(out.Plans[0].Stages) != 3 || len(b.Warnings) == 0 || out.Schedule[0].Plan != "P1" {
		t.Fatalf("provisional plan: %+v %v", out.Plans, b.Warnings)
	}
	valid(t, net, out)

	// A movement left out, an ambiguous approach, a movement in two groups.
	short := setup
	short.SignalGroups = setup.SignalGroups[:2]
	if _, err := buildSetup(in, aps, short, za); err == nil || !strings.Contains(err.Error(), "not in any agency group") || !strings.Contains(err.Error(), "Albion Springs WB lane 1") {
		t.Errorf("unassigned movements: %v", err)
	}
	amb := setup
	amb.SignalGroups = append([]AgencyGroup{{ID: "X", Movements: []MovementRef{{Approach: ApproachRef{Street: "Main Road"}}}}}, setup.SignalGroups[2:]...)
	if _, err := buildSetup(in, aps, amb, za); err == nil || !strings.Contains(err.Error(), "several approaches") {
		t.Errorf("ambiguous approach: %v", err)
	}
	dup := setup
	dup.SignalGroups = append(append([]AgencyGroup(nil), setup.SignalGroups...), AgencyGroup{ID: "Y", Links: []int{3}})
	if _, err := buildSetup(in, aps, dup, za); err == nil || !strings.Contains(err.Error(), "is in groups MR and Y") {
		t.Errorf("duplicate movement: %v", err)
	}
	bad := setup
	bad.Stages = []AgencyStage{{ID: "1", Groups: []string{"NOPE"}}}
	if _, err := buildSetup(in, aps, bad, za); err == nil || !strings.Contains(err.Error(), `unknown signal group "NOPE"`) {
		t.Errorf("unknown group: %v", err)
	}
	if _, err := buildSetup(in, aps, AgencySignalSetup{SignalGroups: []AgencyGroup{{ID: "Z", Movements: []MovementRef{{Approach: ApproachRef{Street: "Albion Springs"}, Turns: []string{"u_turn"}}}}}}, za); err == nil || !strings.Contains(err.Error(), "no movement on Albion Springs WB") {
		t.Errorf("no such turn: %v", err)
	}
}

func TestBuildPlan(t *testing.T) {
	_, in, _ := albion(t)
	// za: amber 4 + all-red 1 = 5 s between stages. The 7 s intergreen
	// A→C does not apply: A never ends as C starts in this sequence.
	in.Intergreens = map[string]map[string]float64{"A": {"C": 7}}
	p, warn, err := buildPlan(&in, AgencyPlan{ID: "AM", CycleS: ptr(100), OffsetS: 30, OffsetReference: "stage_end",
		Stages: []AgencyPlanStage{{Stage: "S1", SplitS: ptr(40)}, {Stage: "S2", GreenS: ptr(8)}, {Stage: "S3", SplitS: ptr(30)}, {Stage: "Stage 4", SplitS: ptr(12)}}}, za)
	if err != nil {
		t.Fatal(err)
	}
	// S1 split 40 - 5 = 35; S3 -> S4 ends A only: 5; S4 -> S1 ends B, starts C, D: 5.
	if p.Stages[0].GreenS != 35 || p.Stages[1].GreenS != 8 || p.Stages[2].GreenS != 25 || p.Stages[3].GreenS != 7 || p.Stages[3].Stage != "S4" {
		t.Fatalf("greens: %+v", p.Stages)
	}
	// Cycle: 35+8+25+7 greens + 4 interstages of 5 = 95, not 100.
	if len(warn) != 1 || !strings.Contains(warn[0], "agency cycle is 100 s") || !strings.Contains(warn[0], "give 95 s") {
		t.Fatalf("warnings: %v", warn)
	}
	if p.OffsetS != 95 { // 30 - 35 = -5, modulo the agency's 100 s cycle
		t.Fatalf("offset %v", p.OffsetS)
	}
	if _, _, err := buildPlan(&in, AgencyPlan{ID: "X", Stages: []AgencyPlanStage{{Stage: "S1", SplitS: ptr(4)}}}, za); err == nil {
		t.Error("a split shorter than the interstage was accepted")
	}
	if _, _, err := buildPlan(&in, AgencyPlan{ID: "X", Stages: []AgencyPlanStage{{Stage: "S9", GreenS: ptr(4)}}}, za); err == nil || !strings.Contains(err.Error(), "unknown stage") {
		t.Errorf("unknown stage: %v", err)
	}
	_, warn, _ = buildPlan(&in, AgencyPlan{ID: "X", Stages: []AgencyPlanStage{{Stage: "S1", GreenS: ptr(3)}, {Stage: "S3", GreenS: ptr(20)}}}, za)
	if len(warn) != 1 || !strings.Contains(warn[0], "below its minimum green 5 s") {
		t.Errorf("min green: %v", warn)
	}
}

func TestCompareLanesAndFindDetectors(t *testing.T) {
	_, in, aps := albion(t)
	c := compareLanes(&in, aps, AgencyApproach{Approach: ApproachRef{Street: "Main Road", Bound: "NB"},
		Lanes: []AgencyLane{{FromKerb: 1, Turns: []string{"through"}}, {FromKerb: 2, Turns: []string{"through"}}, {FromKerb: 3, Turns: []string{"right"}}}})
	if !c.Matches || c.Patch != nil || c.Error != "" {
		t.Fatalf("same layout: %+v", c)
	}
	c = compareLanes(&in, aps, AgencyApproach{Approach: ApproachRef{Street: "Albion Springs", Bound: "WB"},
		Lanes: []AgencyLane{{FromKerb: 1, Turns: []string{"left"}}, {FromKerb: 2, Turns: []string{"through"}}, {FromKerb: 3, Turns: []string{"right"}}}})
	if c.Matches || c.Patch == nil || len(c.Patch.Edges) != 1 || c.Patch.Edges[0].NumLanes != 3 {
		t.Fatalf("lane count: %+v", c)
	}
	var del, addR bool
	for _, cn := range c.Patch.Connections {
		del = del || (cn.Delete && cn.FromLane == 1)
		addR = addR || (!cn.Delete && cn.FromLane == 2)
	}
	if !del || !addR {
		t.Fatalf("turn edits: %+v", c.Patch.Connections)
	}

	d, err := findDetector(AgencyDetector{Approach: &ApproachRef{Street: "Main Rd", Bound: "NB"}, LaneFromKerb: 3}, &in, aps)
	if err != nil || d.Purpose != "stop_line" || !strings.HasSuffix(d.Lane, "_2") {
		t.Fatalf("by lane: %+v %v", d, err)
	}
	if _, err := findDetector(AgencyDetector{Approach: &ApproachRef{Street: "Main Rd", Bound: "NB"}, LaneFromKerb: 5}, &in, aps); err == nil {
		t.Error("lane 5 found")
	}
	if d2, err := findDetector(AgencyDetector{DetectorID: d.ID}, &in, aps); err != nil || d2.ID != d.ID {
		t.Errorf("by id: %v", err)
	}
	if d3, err := findDetector(AgencyDetector{Lon: &d.Lon, Lat: &d.Lat}, &in, aps); err != nil || d3.ID != d.ID {
		t.Errorf("by position: %v %v", d3, err)
	}
}
