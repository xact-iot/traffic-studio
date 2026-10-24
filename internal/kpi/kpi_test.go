package kpi

import (
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

const tripXML = `<?xml version="1.0"?>
<tripinfos>
  <tripinfo id="a" depart="100" arrival="200" duration="100" routeLength="1000" timeLoss="20" waitingTime="5" vType="passenger"/>
  <tripinfo id="b" depart="1000" arrival="1300" duration="300" routeLength="2000" timeLoss="120" waitingTime="60" vType="passenger"/>
  <tripinfo id="c" depart="1100" arrival="1200" duration="100" routeLength="1500" timeLoss="10" waitingTime="0" vType="heavy"/>
  <tripinfo id="d" depart="1200" arrival="-1" duration="600" routeLength="500" timeLoss="400" waitingTime="300" vType="passenger"/>
</tripinfos>`

func TestSummariseExcludesWarmup(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "tripinfo.xml.gz")
	f, _ := os.Create(p)
	gz := gzip.NewWriter(f)
	gz.Write([]byte(tripXML))
	gz.Close()
	f.Close()
	trips, partial, err := ReadTripinfo(p)
	if err != nil || partial || len(trips) != 4 {
		t.Fatalf("%v %v %d", err, partial, len(trips))
	}
	s := Summarise(trips, Statistics{Loaded: 4, Inserted: 4, Teleports: 1}, 900, 1800)
	// Trip a departs in warm-up; d is unfinished (counts to VKT/VHT, not travel time).
	if s.Trips != 2 || s.MeanTravelTimeS != 200 || s.MeanDelayS != 65 {
		t.Fatalf("summary %+v", s)
	}
	if s.VKT != 4 || s.P85TravelTimeS != 300 {
		t.Fatalf("VKT %.1f p85 %.0f", s.VKT, s.P85TravelTimeS)
	}
	if len(s.DataQualityNotes) != 1 {
		t.Fatalf("teleport note expected: %v", s.DataQualityNotes)
	}
}

func TestTruncatedTripinfoIsPartial(t *testing.T) {
	p := filepath.Join(t.TempDir(), "tripinfo.xml")
	os.WriteFile(p, []byte(tripXML[:300]), 0o644)
	trips, partial, err := ReadTripinfo(p)
	if err != nil || !partial || len(trips) == 0 || len(trips) >= 4 {
		t.Fatalf("a truncated file must return its complete records and be marked partial: %d %v %v", len(trips), partial, err)
	}
}
