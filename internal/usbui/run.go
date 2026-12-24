package usbui

import (
	"context"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Maderaojen/instrumenta/internal/sys"
	"github.com/Maderaojen/instrumenta/internal/tui"
	"github.com/Maderaojen/instrumenta/internal/usb"
	"github.com/Maderaojen/specula/browse"
)

type stepStatus int

const (
	stPending stepStatus = iota
	stRunning
	stDone
	stFailed
	stSkipped
)

// runState follows a plan, or a backup, while it runs.
type runState struct {
	title     string
	steps     []sys.Step
	status    []stepStatus
	cur       int
	lines     []string
	bytes     int64
	total     int64
	files     int64
	current   string
	started   time.Time
	stepStart time.Time
	finished  bool
	err       error
	ended     time.Time
	dry       bool

	cancel      context.CancelFunc
	cancelAsked bool
	ch          chan tea.Msg

	after  action
	target string

	backup       *backupJob
	backupResult *usb.BackupResult

	io ioWatch // I/O of a Watch step

	busy    string       // the mount point umount called busy
	holders []usb.Holder // who keeps it busy
}

// ioWatch samples a block device's I/O counters while a step runs.
type ioWatch struct {
	dev    string
	base   [2]int64 // read, written when the step started
	last   [2]int64
	lastAt time.Time
	rate   [2]float64 // bytes/s over the last sample
	ok     bool
}

// sample reads the counters; called about once a second.
func (w *ioWatch) sample(dev string) {
	r, wr, err := usb.IOStat(dev)
	if err != nil {
		w.ok = false
		return
	}
	now := time.Now()
	if dev != w.dev || !w.ok {
		*w = ioWatch{dev: dev, base: [2]int64{r, wr}, last: [2]int64{r, wr}, lastAt: now, ok: true}
		return
	}
	if dt := now.Sub(w.lastAt).Seconds(); dt >= 0.5 {
		w.rate = [2]float64{float64(r-w.last[0]) / dt, float64(wr-w.last[1]) / dt}
		w.last, w.lastAt = [2]int64{r, wr}, now
	}
}

func (r *runState) finish(err error) {
	r.finished, r.err, r.ended = true, err, time.Now()
	if r.cancel != nil {
		r.cancel()
	}
}

func (r *runState) cancelNow() {
	r.cancelAsked = true
	if r.cancel != nil {
		r.cancel()
	}
}

// ctx is a context that ends when the run is cancelled.
func (r *runState) ctx() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	old := r.cancel
	r.cancel = func() {
		cancel()
		if old != nil {
			old()
		}
	}
	return ctx
}

// openBrowser hands the screen to the file browser on a mount point.
func (m *Model) openBrowser(root string, p usb.Partition) tea.Cmd {
	title := p.Name
	if p.Label != "" {
		title += " " + p.Label
	}
	m.bw = browse.New(root, title, tui.Viewing(m.dry), m.w, m.h)
	m.scr = scrBrowse
	return nil
}

// --- small helpers -----------------------------------------------------------

func freeSpace(path string) (int64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, false
	}
	return int64(st.Bavail) * int64(st.Bsize), true
}

// estimate guesses how long reading or writing n bytes takes at mbps MB/s.
func estimate(n int64, mbps float64) string {
	secs := float64(n) / (mbps * 1e6)
	switch {
	case secs < 90:
		return "1 分鐘"
	case secs < 3600:
		return itoa(int64(secs/60+0.5)) + " 分鐘"
	default:
		return itoa(int64(secs/3600)) + " 小時 " + itoa(int64(secs/60)%60) + " 分"
	}
}

func duration(d time.Duration) string {
	d = d.Round(time.Second)
	h, mnt, s := int64(d.Hours()), int64(d.Minutes())%60, int64(d.Seconds())%60
	if h > 0 {
		return itoa(h) + ":" + pad2(mnt) + ":" + pad2(s)
	}
	return itoa(mnt) + ":" + pad2(s)
}

func pad2(n int64) string {
	if n < 10 {
		return "0" + itoa(n)
	}
	return itoa(n)
}
