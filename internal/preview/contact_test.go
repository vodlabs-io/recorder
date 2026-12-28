package preview

import (
	"bytes"
	"image"
	"sync"
	"testing"
	"time"
)

// TestContactSheetsAtOnce: recordings that end together have their sheets drawn
// together, and each comes out as it does alone.
func TestContactSheetsAtOnce(t *testing.T) {
	info := Info{Width: 160, Height: 90, Duration: time.Hour}
	shots := make([]Shot, 16)
	for i := range shots {
		shots[i] = Shot{At: time.Duration(i) * 217 * time.Second, Img: image.NewGray(image.Rect(0, 0, 160, 90))}
	}
	sheet := func() []byte {
		out, err := ContactSheet(info, 480, []string{"File Name: 0123456789 abcdefghijklmnopqrstuvwxyz", "Duration: 1:00:00"}, shots)
		if err != nil {
			t.Error(err)
		}
		return out
	}
	alone := sheet()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 5 {
				if !bytes.Equal(sheet(), alone) {
					t.Error("a sheet drawn beside others differs from one drawn alone")
				}
			}
		})
	}
	wg.Wait()
}
