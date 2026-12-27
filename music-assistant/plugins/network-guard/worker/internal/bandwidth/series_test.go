package bandwidth

import "testing"

func TestFiveMinuteHistory(t *testing.T) {
	const now int64 = 86423
	read := func(sec int64) [2]int64 { return [2]int64{sec, sec * 2} }
	rows := Collect(now, now-LiveSeconds, read)
	if len(rows) != 300 {
		t.Fatalf("got %d seconds of history", len(rows))
	}
	for i, row := range rows {
		if row != read(now-300+int64(i)) {
			t.Fatalf("row %d: unexpected sample %v", i, row)
		}
	}
	fresh := Collect(now, now-1, read)
	if fresh[298] != [2]int64{} || fresh[299] != read(now-1) {
		t.Fatal("new process must only include completed seconds since startup")
	}
}
