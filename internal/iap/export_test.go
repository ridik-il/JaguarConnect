package iap

import "time"

// SetNotifyInterval changes the notification period for a test.
func SetNotifyInterval(d time.Duration) (restore func()) {
	old := notifyInterval
	notifyInterval = d
	return func() { notifyInterval = old }
}

// SetRateWait changes how long the iPod waits for the head unit's sample
// rates before it asks, for a test.
func SetRateWait(d time.Duration) (restore func()) {
	old := rateWait
	rateWait = d
	return func() { rateWait = old }
}
