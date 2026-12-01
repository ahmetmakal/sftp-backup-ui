package sysops

import (
	"sync"
	"time"
)

const (
	netHistoryStep   = 10 * time.Second
	netHistoryPoints = 360 // 1 hour at netHistoryStep
)

var netHist struct {
	sync.Mutex
	rx []float64 // bytes/s, oldest first
}

// StartNetHistory samples the main NIC's receive rate every netHistoryStep
// and keeps the last hour in memory, so the dashboard graph has data even
// when no browser was open. The history is lost on restart.
func StartNetHistory() {
	go func() {
		iface := defaultInterface()
		prev, _, ok := readNetDev(iface)
		last := time.Now()
		for range time.Tick(netHistoryStep) {
			if iface == "" {
				iface = defaultInterface()
			}
			cur, _, ok2 := readNetDev(iface)
			now := time.Now()
			if ok && ok2 {
				netHist.Lock()
				netHist.rx = append(netHist.rx, delta(cur, prev)/now.Sub(last).Seconds())
				if len(netHist.rx) > netHistoryPoints {
					netHist.rx = netHist.rx[len(netHist.rx)-netHistoryPoints:]
				}
				netHist.Unlock()
			}
			prev, ok, last = cur, ok2, now
		}
	}()
}

// NetHistory returns a copy of the recorded receive rates (bytes/s, oldest
// first) and the spacing between points in seconds.
func NetHistory() ([]float64, int) {
	netHist.Lock()
	defer netHist.Unlock()
	return append([]float64(nil), netHist.rx...), int(netHistoryStep / time.Second)
}
