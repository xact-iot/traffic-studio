package demand

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
)

func TestPeriodAndClass(t *testing.T) {
	if Period(7*3600) != "am" || Period(12*3600) != "midday" || Period(17*3600) != "pm" {
		t.Fatal("period")
	}
	if classFactor("highway.primary_link") != 0.9 || classFactor("highway.residential") != 0.12 {
		t.Fatal("class factor")
	}
}

func TestPoissonMean(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for _, mean := range []float64{3, 400} {
		sum := 0
		for range 2000 {
			sum += poisson(r, mean)
		}
		if got := float64(sum) / 2000; got < mean*0.95 || got > mean*1.05 {
			t.Fatalf("mean %.1f, got %.1f", mean, got)
		}
	}
}

const routes = `<routes>
    <vehicle id="t0" type="passenger" depart="1.00">
        <route edges="a b c"/>
    </vehicle>
    <vehicle id="t1" type="passenger" depart="2.00">
        <route edges="b c"/>
    </vehicle>
    <vehicle id="t2" type="heavy" depart="3.00">
        <route edges="c a"/>
    </vehicle>
</routes>
`

func TestSubsetsAreNested(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "r.xml")
	os.WriteFile(src, []byte(routes), 0o644)
	ids := func(f float64) map[string]bool {
		out := map[string]bool{}
		dst := filepath.Join(dir, "s.xml")
		if _, err := subset(src, dst, f); err != nil {
			t.Fatal(err)
		}
		scanVehicles(dst, func(id string, _ []string) { out[id] = true })
		return out
	}
	all, half := ids(1), ids(0.5)
	if len(all) != 3 {
		t.Fatal("full subset", all)
	}
	for id := range half {
		if !all[id] {
			t.Fatal("subset not nested")
		}
	}
	if n, _ := CountVehicles(src); n != 3 {
		t.Fatal("count", n)
	}
}

// TestSubsetIsEvenOverTime: vehicle IDs are numbered in departure order,
// so a subset must thin every part of the period alike, not drop runs of
// consecutive IDs.
func TestSubsetIsEvenOverTime(t *testing.T) {
	for _, f := range []float64{0.25, 0.42, 0.75} {
		for block := 0; block < 40; block++ {
			kept := 0
			for i := block * 100; i < (block+1)*100; i++ {
				if idFraction(fmt.Sprintf("t%d", i)) < f {
					kept++
				}
			}
			if lo, hi := 100*f-20, 100*f+20; float64(kept) < lo || float64(kept) > hi {
				t.Fatalf("factor %.2f keeps %d of IDs t%d to t%d", f, kept, block*100, (block+1)*100-1)
			}
		}
	}
}

func TestWriteTypes(t *testing.T) {
	p := filepath.Join(t.TempDir(), "v.xml")
	if err := WriteTypes(p); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if len(b) < 200 {
		t.Fatal("types file too small")
	}
	if _, ok := TypeByID("minibus_taxi"); !ok {
		t.Fatal("minibus taxi type missing")
	}
}
