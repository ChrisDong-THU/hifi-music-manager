// Package bandwidth shares the rolling chart and day boundary with the preview.
package bandwidth

const LiveSeconds = 5 * 60

// Collect returns completed seconds only. Before startup the chart is empty.
func Collect(end, since int64, read func(int64) [2]int64) [LiveSeconds][2]int64 {
	var history [LiveSeconds][2]int64
	start := end - LiveSeconds
	for sec := max(start, since); sec < end; sec++ {
		history[sec-start] = read(sec)
	}
	return history
}
