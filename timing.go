package main

import (
	"fmt"
	"time"
)

type frameTiming struct {
	unchanged                     int
	reply, armor, inflate, output time.Duration
}

func (t *frameTiming) report(saved int) {
	fmt.Printf("Unchanged snapshots skipped on scope: %d\n", t.unchanged)
	if saved == 0 {
		return
	}
	ms := func(d time.Duration) float64 { return d.Seconds() * 1000 / float64(saved) }
	fmt.Printf("%d frames, mean ms/frame: request to reply %.1f; host base64 %.2f; inflate and expand %.2f; output %.2f\n", saved, ms(t.reply), ms(t.armor), ms(t.inflate), ms(t.output))
}
