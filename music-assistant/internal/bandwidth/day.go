package bandwidth

import "time"

// Match nano's civil day even when the container runs in UTC.
var shanghai = time.FixedZone("UTC+8", 8*60*60)

func Midnight(now time.Time) int64 {
	y, m, d := now.In(shanghai).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, shanghai).Unix()
}
