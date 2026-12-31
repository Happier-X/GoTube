// Adapted from MyDouyin ce63a428cf4f (Apache-2.0). See ../NOTICE.
package media

import "time"

const SubtitleSampleRate = 16000

type SubtitlePCM struct {
	Start, End time.Duration
	Samples    []int16
}
