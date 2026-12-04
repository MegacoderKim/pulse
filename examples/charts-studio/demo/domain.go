package demo

import (
	"fmt"
	"math"
	"math/rand"

	"github.com/MegacoderKim/pulse/charts"
)

func tickerSeed(ticker string) (int64, float64, float64) {
	switch ticker {
	case "NEON":
		return 202, 245.0, 0.028
	case "ORBIT":
		return 303, 88.5, 0.036
	case "QUARTZ":
		return 404, 412.0, 0.018
	default:
		return 101, 142.0, 0.022
	}
}

func generateCandles(ticker string, count int) ([]charts.Candle, float64, float64) {
	seed, price, vol := tickerSeed(ticker)
	rng := rand.New(rand.NewSource(seed + int64(count)*7))
	out := make([]charts.Candle, 0, count)
	firstOpen := price

	for i := 0; i < count; i++ {
		open := price
		drift := 0.0018
		chg := (drift + vol*rng.NormFloat64()) * open
		closeP := math.Max(10.0, open+chg)
		wickUp := math.Abs(rng.NormFloat64()) * open * vol * 0.65
		wickDn := math.Abs(rng.NormFloat64()) * open * vol * 0.65
		high := math.Max(open, closeP) + wickUp
		low := math.Max(5.0, math.Min(open, closeP)-wickDn)
		volume := 1200 + math.Abs(chg/open)*48000 + rng.Float64()*900
		out = append(out, charts.Candle{
			Label:  fmt.Sprintf("D%02d", i+1),
			Open:   open,
			High:   high,
			Low:    low,
			Close:  closeP,
			Volume: volume,
		})
		price = closeP
	}
	pctChg := ((price - firstOpen) / firstOpen) * 100.0
	return out, price, pctChg
}

func generateForecastFan(growthPct, uncertaintyPct float64) []charts.BandPoint {
	months := []string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec", "Jan+1", "Feb+1", "Mar+1", "Apr+1"}
	base := []float64{310, 328, 342, 355, 378, 396, 418, 440}
	out := make([]charts.BandPoint, 0, len(months))
	for i, v := range base {
		out = append(out, charts.BandPoint{
			Label:  months[i],
			Median: v, P25: v, P75: v, P10: v, P90: v,
		})
	}
	curr := base[len(base)-1]
	monthlyG := growthPct / 12.0 / 100.0
	for step := 1; step <= len(months)-len(base); step++ {
		curr = curr * (1.0 + monthlyG)
		spread := curr * (uncertaintyPct / 100.0) * math.Sqrt(float64(step)/4.0)
		out = append(out, charts.BandPoint{
			Label:      months[len(base)+step-1],
			IsForecast: true,
			Median:     curr,
			P25:        math.Max(20, curr-spread*0.48),
			P75:        curr + spread*0.48,
			P10:        math.Max(10, curr-spread),
			P90:        curr + spread,
		})
	}
	return out
}

func generateWaterfallAndDonut(growthPct, uncertaintyPct float64) ([]charts.WaterfallStep, []charts.DonutSlice, float64) {
	startMRR := 440.0
	newBiz := math.Round(70.0 + math.Max(0, growthPct)*4.2)
	expansion := math.Round(38.0 + math.Max(0, growthPct)*1.9)
	contraction := -math.Round(12.0 + uncertaintyPct*0.55)
	churn := -math.Round(18.0 + uncertaintyPct*0.95)
	endMRR := startMRR + newBiz + expansion + contraction + churn

	wf := []charts.WaterfallStep{
		{Label: "Start MRR", Delta: startMRR, IsTotal: true},
		{Label: "New Biz", Delta: newBiz},
		{Label: "Expansion", Delta: expansion},
		{Label: "Contraction", Delta: contraction},
		{Label: "Churn", Delta: churn},
		{Label: "End MRR", IsTotal: true},
	}

	donut := []charts.DonutSlice{
		{Label: "Cloud Core", Value: math.Round(endMRR * 0.44), Color: "#6366f1"},
		{Label: "Analytics", Value: math.Round(endMRR * 0.25), Color: "#0d9488"},
		{Label: "Security", Value: math.Round(endMRR * 0.19), Color: "#f59e0b"},
		{Label: "Enterprise SLA", Value: math.Round(endMRR * 0.12), Color: "#e11d48"},
	}
	return wf, donut, endMRR
}

func generateLatencyHeatmap(profile string) ([]string, []string, [][]float64) {
	days := []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"}
	hours := make([]string, 24)
	for h := 0; h < 24; h++ {
		hours[h] = fmt.Sprintf("%02dh", h)
	}
	rng := rand.New(rand.NewSource(777))
	grid := make([][]float64, len(days))
	for d := range days {
		grid[d] = make([]float64, 24)
		weekend := d >= 5
		for h := 0; h < 24; h++ {
			base := 18.0 + rng.Float64()*8.0
			switch profile {
			case "global_24x7":
				base += 28.0 + 20.0*math.Sin(float64(h)/24.0*4*math.Pi)
			case "batch_night":
				if h >= 1 && h <= 5 {
					base += 82.0 + rng.Float64()*24.0
				} else {
					base += 14.0
				}
			case "spike_incident":
				if d == 2 && h >= 13 && h <= 17 {
					base += 145.0 + rng.Float64()*35.0
				} else if !weekend && h >= 9 && h <= 18 {
					base += 42.0
				}
			default: // business_hours
				if !weekend && h >= 9 && h <= 17 {
					peak := math.Exp(-math.Pow(float64(h)-13.5, 2) / 14.0)
					base += 78.0 * peak
				} else if weekend {
					base *= 0.7
				}
			}
			grid[d][h] = math.Round(base*10) / 10
		}
	}
	return days, hours, grid
}

func generateScatter(profile string) []charts.BubblePoint {
	seed := int64(900)
	mult := 1.0
	switch profile {
	case "global_24x7":
		seed, mult = 901, 1.25
	case "batch_night":
		seed, mult = 902, 0.85
	case "spike_incident":
		seed, mult = 903, 1.55
	}
	rng := rand.New(rand.NewSource(seed))
	clusters := []string{"Core", "Edge", "ML", "Batch"}
	pts := make([]charts.BubblePoint, 0, 28)
	for i := 0; i < 28; i++ {
		cl := clusters[i%len(clusters)]
		x := 12.0 + float64(i)*3.1 + rng.Float64()*16.0
		y := (180.0 + x*11.5 + rng.NormFloat64()*110.0) * mult
		if y < 60 {
			y = 60
		}
		w := 25.0 + rng.Float64()*180.0
		pts = append(pts, charts.BubblePoint{
			Label:   fmt.Sprintf("svc-%02d", i+1),
			Cluster: cl,
			X:       math.Round(x*10) / 10,
			Y:       math.Round(y),
			Weight:  w,
		})
	}
	return pts
}
