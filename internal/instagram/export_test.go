package instagram

// ReadAtOnce drops the waits between reads of the manifest and between batches
// of a playlist.
func ReadAtOnce() { refreshEvery, advanceEvery = 0, 0 }

// Restart forgets what a recorder that restarts forgets.
func Restart() {
	resumePoints.Lock()
	defer resumePoints.Unlock()
	resumePoints.numbers, resumePoints.order = map[string]int64{}, nil
}
