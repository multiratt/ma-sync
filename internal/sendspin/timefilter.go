package sendspin

import (
	"math"
	"sync"
)

// TimeFilter implements the 2D Kalman clock offset/drift filter from Sendspin Spec §9.1.
type TimeFilter struct {
	mu sync.Mutex

	offset     float64
	drift      float64
	pOO        float64
	pOD        float64
	pDD        float64
	lastUpdate int64
	count      int
	useDrift   bool
}

const (
	tfProcessStdDev      = 0.0
	tfDriftProcessStdDev = 1e-11
	tfForgetFactor       = 2.0
	tfAdaptiveCutoff     = 3.0
	tfMinSamples         = 100
	tfDriftSigThreshold  = 2.0
	tfMaxErrorScale      = 0.5
)

func NewTimeFilter() *TimeFilter {
	return &TimeFilter{
		pOO: math.Inf(1),
	}
}

func (f *TimeFilter) Count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.count
}

func (f *TimeFilter) OffsetUS() float64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.offset
}

// Update ingests a single NTP-style time measurement (all timestamps in microseconds).
func (f *TimeFilter) Update(t1, t2, t3, t4 int64) {
	measurement := float64(((t2 - t1) + (t3 - t4)) / 2)
	maxError := ((t4 - t1) - (t3 - t2)) / 2
	timeAdded := t4

	f.mu.Lock()
	defer f.mu.Unlock()

	if (f.count > 0 && timeAdded <= f.lastUpdate) || maxError <= 0 {
		return
	}
	dt := float64(timeAdded - f.lastUpdate)
	f.lastUpdate = timeAdded

	r := math.Pow(tfMaxErrorScale*float64(maxError), 2)

	if f.count == 0 {
		f.offset = measurement
		f.pOO = r
		f.drift = 0
		f.count = 1
		return
	}
	if f.count == 1 {
		f.drift = (measurement - f.offset) / dt
		f.pDD = (f.pOO + r) / (dt * dt)
		f.offset = measurement
		f.pOO = r
		f.count = 2
		return
	}

	offsetP := f.offset + f.drift*dt
	pOOP := f.pOO + 2*f.pOD*dt + f.pDD*dt*dt + tfProcessStdDev*tfProcessStdDev*dt
	pODP := f.pOD + f.pDD*dt
	pDDP := f.pDD + tfDriftProcessStdDev*tfDriftProcessStdDev*dt

	y := measurement - offsetP
	if f.count < tfMinSamples {
		f.count++
	} else if math.Abs(y) > tfAdaptiveCutoff*float64(maxError) {
		ff2 := tfForgetFactor * tfForgetFactor
		pOOP *= ff2
		pODP *= ff2
		pDDP *= ff2
	}

	s := pOOP + r
	kO := pOOP / s
	kD := pODP / s
	f.offset = offsetP + kO*y
	f.drift = f.drift + kD*y
	f.pOO = pOOP - kO*pOOP
	f.pOD = pODP - kD*pOOP
	f.pDD = pDDP - kD*pODP
	f.useDrift = f.drift*f.drift > tfDriftSigThreshold*tfDriftSigThreshold*f.pDD
}

// ComputeClientTime maps a server timestamp (us) to local monotonic clock (us).
func (f *TimeFilter) ComputeClientTime(tServer int64) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.count == 0 {
		return tServer
	}
	d := 0.0
	if f.useDrift {
		d = f.drift
	}
	return int64(math.Round((float64(tServer) - f.offset + d*float64(f.lastUpdate)) / (1.0 + d)))
}

// ComputeServerTime maps a local monotonic clock (us) to server timestamp (us).
func (f *TimeFilter) ComputeServerTime(tClient int64) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.count == 0 {
		return tClient
	}
	d := 0.0
	if f.useDrift {
		d = f.drift
	}
	return tClient + int64(math.Round(f.offset+d*float64(tClient-f.lastUpdate)))
}
