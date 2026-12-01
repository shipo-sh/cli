package main

import (
	"flag"
	"fmt"
	"math"
	"net/url"
	"strings"
)

type metrics struct {
	Step   int                     `json:"step"`
	Series map[string][][2]float64 `json:"series"`
}

func metricsCmd(args []string) error {
	fs := flag.NewFlagSet("metrics", flag.ExitOnError)
	since := fs.String("since", "1h", "period: 30m, 6h, 7d…")
	db := fs.String("db", "", "a database's metrics instead")
	fs.Parse(args)
	c, l, err := linked()
	if err != nil {
		return err
	}
	path, title := "/v1/services/"+l.ServiceID+"/metrics", l.Project+"/"+l.Service
	if *db != "" {
		d, err := findDatabase(c, l, *db)
		if err != nil {
			return err
		}
		path, title = "/v1/databases/"+d.ID+"/metrics", l.Project+"/"+d.Slug
	}
	var m metrics
	if err := c.do("GET", path+"?since="+url.QueryEscape(*since), nil, &m); err != nil {
		return err
	}
	fmt.Printf("%s, last %s (one point every %s)\n\n", title, *since, human(m.Step))
	rows := []struct {
		key, label string
		f          func(float64) string
	}{
		{"cpu", "CPU", func(v float64) string { return fmt.Sprintf("%.2f vCPU", v) }},
		{"memory", "memory", byteSize},
		{"instances", "instances", func(v float64) string { return fmt.Sprintf("%.0f", v) }},
		{"netIn", "network in", rate},
		{"netOut", "network out", rate},
		{"requests", "requests", func(v float64) string { return fmt.Sprintf("%.2f/s", v) }},
		{"errors", "5xx errors", func(v float64) string { return fmt.Sprintf("%.2f/s", v) }},
		{"p95", "latency p95", func(v float64) string { return fmt.Sprintf("%.0f ms", v*1000) }},
	}
	for _, r := range rows {
		pts, ok := m.Series[r.key]
		if !ok {
			continue
		}
		if len(pts) == 0 {
			fmt.Printf("  %-12s %s\n", r.label, "no data yet")
			continue
		}
		vals := make([]float64, len(pts))
		peak := 0.0
		for i, p := range pts {
			vals[i] = p[1]
			peak = math.Max(peak, p[1])
		}
		fmt.Printf("  %-12s %s  now %-12s peak %s\n", r.label, spark(vals, 48), r.f(vals[len(vals)-1]), r.f(peak))
	}
	return nil
}

// spark draws values as a line of block characters, resampled to width (the max of each bucket).
func spark(vals []float64, width int) string {
	if len(vals) > width {
		out := make([]float64, width)
		for i := range out {
			a, b := i*len(vals)/width, (i+1)*len(vals)/width
			for _, v := range vals[a:b] {
				out[i] = math.Max(out[i], v)
			}
		}
		vals = out
	}
	hi := 0.0
	for _, v := range vals {
		hi = math.Max(hi, v)
	}
	bars := []rune("▁▂▃▄▅▆▇█")
	var b strings.Builder
	for _, v := range vals {
		i := 0
		if hi > 0 {
			i = int(v / hi * float64(len(bars)-1))
		}
		b.WriteRune(bars[i])
	}
	return b.String() + strings.Repeat(" ", width-len(vals))
}

func byteSize(v float64) string {
	switch {
	case v >= 1<<30:
		return fmt.Sprintf("%.1f GB", v/(1<<30))
	case v >= 1<<20:
		return fmt.Sprintf("%.0f MB", v/(1<<20))
	}
	return fmt.Sprintf("%.0f KB", v/(1<<10))
}

func rate(v float64) string { return byteSize(v) + "/s" }

func human(sec int) string {
	if sec%3600 == 0 {
		return fmt.Sprintf("%dh", sec/3600)
	}
	if sec%60 == 0 {
		return fmt.Sprintf("%dmin", sec/60)
	}
	return fmt.Sprintf("%ds", sec)
}
