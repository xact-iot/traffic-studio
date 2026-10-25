package kpi

import (
	"math"
	"sort"
)

// TripStats are trip distributions (KPI-05) over the measurement period.
type TripStats struct {
	All     Distribution            `json:"all"`
	ByClass map[string]Distribution `json:"by_class"`
	// Histogram of travel times: counts per BinS-wide bin from 0.
	BinS      float64 `json:"bin_s"`
	Histogram []int   `json:"histogram"`
}

type Distribution struct {
	N            int     `json:"n"`
	MeanTravelS  float64 `json:"mean_travel_s"`
	MedianTravel float64 `json:"median_travel_s"`
	P85Travel    float64 `json:"p85_travel_s"`
	P95Travel    float64 `json:"p95_travel_s"`
	MeanDelayS   float64 `json:"mean_delay_s"`
	MedianDelay  float64 `json:"median_delay_s"`
	P85Delay     float64 `json:"p85_delay_s"`
	P95Delay     float64 `json:"p95_delay_s"`
}

// Percentile returns the p-th percentile (0..1) of sorted values
// (nearest rank).
func Percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	i := int(math.Ceil(p*float64(len(sorted)))) - 1
	if i < 0 {
		i = 0
	}
	return sorted[i]
}

func distribution(travel, delay []float64) Distribution {
	d := Distribution{N: len(travel)}
	if d.N == 0 {
		return d
	}
	sort.Float64s(travel)
	sort.Float64s(delay)
	var st, sd float64
	for i := range travel {
		st += travel[i]
		sd += delay[i]
	}
	n := float64(d.N)
	d.MeanTravelS, d.MeanDelayS = round1(st/n), round1(sd/n)
	d.MedianTravel, d.P85Travel, d.P95Travel = Percentile(travel, 0.5), Percentile(travel, 0.85), Percentile(travel, 0.95)
	d.MedianDelay, d.P85Delay, d.P95Delay = round1(Percentile(delay, 0.5)), round1(Percentile(delay, 0.85)), round1(Percentile(delay, 0.95))
	return d
}

// TripDistributions summarises finished trips departing in the
// measurement period, by vehicle class (vType).
func TripDistributions(trips []Trip, from, to float64) *TripStats {
	ts := &TripStats{ByClass: map[string]Distribution{}, BinS: 30}
	var at, ad []float64
	ct, cd := map[string][]float64{}, map[string][]float64{}
	for _, t := range trips {
		if t.Unfinished || t.Depart < from || t.Depart >= to {
			continue
		}
		at, ad = append(at, t.Duration), append(ad, t.TimeLoss)
		ct[t.VType], cd[t.VType] = append(ct[t.VType], t.Duration), append(cd[t.VType], t.TimeLoss)
		b := int(t.Duration / ts.BinS)
		if b > 119 {
			b = 119 // last bin: an hour and more
		}
		for len(ts.Histogram) <= b {
			ts.Histogram = append(ts.Histogram, 0)
		}
		ts.Histogram[b]++
	}
	ts.All = distribution(at, ad)
	for k := range ct {
		ts.ByClass[k] = distribution(ct[k], cd[k])
	}
	return ts
}
