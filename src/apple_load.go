package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sort"
	"sync"
	"time"
)

const (
	appleDownload = iota
	appleUpload
	appleDirections
)

const appleConnections = 4
const appleInitialPostSize = 256 << 10
const applePostSize = 4 << 20
const appleProbeInterval = 250 * time.Millisecond

var appleDirectionNames = [appleDirections]string{"download", "upload"}

type applePhase struct {
	ctx    context.Context
	cancel context.CancelFunc
	start  time.Time
	stop   time.Time
	cfg    appleRunConfig
	opts   cliOptions
	urls   appleEndpoints

	mu        sync.Mutex
	quota     chan struct{}
	workers   []*appleWorker
	running   int
	nextProbe int
	dirs      [appleDirections]appleDirection
}

type appleDirection struct {
	remaining int64
	payload   int64
	scheduled int64
	pending   int
	active    int
	epoch     uint64
	transfers int
	err       error
}

type appleWorker struct {
	phase      *applePhase
	direction  int
	conn       appleConn
	uploadSize int64
	transfer   *appleTransfer
}

func runApplePhase(ctx context.Context, opts cliOptions, cfg appleRunConfig, urls appleEndpoints, selected [appleDirections]bool, observe func(any)) (applePhaseDetails, [appleDirections]error, float64) {
	start := time.Now()
	ctx, cancel := context.WithDeadline(ctx, start.Add(cfg.phaseDuration))
	defer cancel()
	p := applePhase{ctx: ctx, cancel: cancel, start: start, opts: opts, cfg: cfg, urls: urls}
	p.dirs[appleDownload].remaining = cfg.downloadCap
	p.dirs[appleUpload].remaining = cfg.uploadCap
	for direction, enabled := range selected {
		if enabled {
			for range appleConnections {
				p.workers = append(p.workers, &appleWorker{phase: &p, direction: direction})
			}
		}
	}
	p.running = len(p.workers)
	stopped := make(chan struct{})
	stopWatch := context.AfterFunc(ctx, func() {
		p.mu.Lock()
		p.stopLocked()
		p.mu.Unlock()
		close(stopped)
	})
	var payload []byte
	if selected[appleUpload] {
		payload = make([]byte, min(applePostSize, cfg.uploadCap))
	}
	var workers sync.WaitGroup
	for _, w := range p.workers {
		workers.Go(func() { w.run(payload) })
	}
	probes := make(chan [][2]float64, 1)
	go func() { probes <- p.probePairs(selected) }()
	var progress sync.WaitGroup
	if observe != nil {
		progress.Go(func() {
			for waitContext(ctx, 250*time.Millisecond) {
				p.mu.Lock()
				update := tuiAppleLoadMsg{selected: selected, elapsedMS: appleMillis(time.Since(start))}
				for i, direction := range p.dirs {
					update.payload[i] = direction.payload
				}
				p.mu.Unlock()
				observe(update)
			}
		})
	}
	workers.Wait()
	if !stopWatch() {
		<-stopped
	}
	pairs := <-probes
	progress.Wait()
	details := applePhaseDetails{ElapsedMS: appleMillis(p.stop.Sub(p.start)), ProbePairs: len(pairs)}
	var failures [appleDirections]error
	for i, d := range p.dirs {
		if selected[i] {
			details.Directions = append(details.Directions, appleLoadDetails{
				Direction: appleDirectionNames[i], PayloadBytes: d.payload, ScheduledBytes: d.scheduled, Transfers: d.transfers,
			})
			failures[i] = d.err
		}
	}
	return details, failures, appleRPM(pairs)
}

// Freeze the denominator before canceling and joining outstanding requests.
func (p *applePhase) stopLocked() {
	if p.stop.IsZero() {
		p.stop = time.Now()
		deadline, _ := p.ctx.Deadline()
		if deadline.Before(p.stop) {
			p.stop = deadline
			if p.stop.Before(p.start) {
				p.stop = p.start
			}
		}
		p.cancel()
	}
}

func (w *appleWorker) run(payload []byte) {
	p := w.phase
	defer func() {
		p.mu.Lock()
		p.running--
		if p.running == 0 {
			p.stopLocked()
		}
		p.mu.Unlock()
		if w.conn.close != nil {
			w.conn.close()
		}
	}()
	var buffer []byte
	w.uploadSize = appleInitialPostSize
	if w.direction == appleDownload {
		buffer = make([]byte, 32<<10)
	}
	for p.ctx.Err() == nil {
		more, err := w.load(buffer, payload)
		if err != nil && p.ctx.Err() == nil {
			p.mu.Lock()
			if p.dirs[w.direction].err == nil {
				p.dirs[w.direction].err = err
			}
			p.mu.Unlock()
		}
		if !more || err != nil {
			return
		}
	}
}

func (w *appleWorker) load(buffer, payload []byte) (bool, error) {
	p := w.phase
	ctx, cancel := context.WithTimeout(p.ctx, p.opts.timeout)
	defer cancel()
	u := p.urls.large
	if w.direction == appleUpload {
		u = p.urls.upload
	}
	if w.conn.close == nil {
		conn, err := p.cfg.dial(ctx, u, p.urls.edge, p.opts.protocol)
		if err != nil {
			return false, appleNetworkError(p.opts.protocol+" load connection", err)
		}
		w.conn = conn
	}
	transfer := &appleTransfer{worker: w}
	defer transfer.finish()
	if w.direction == appleUpload {
		return w.upload(ctx, u, payload, transfer)
	}
	return w.download(ctx, u, buffer, transfer)
}

type appleTransfer struct {
	worker   *appleWorker
	finished bool // protected by the phase mutex, including HTTP write callbacks
}

func (t *appleTransfer) startLocked() {
	w := t.worker
	if !t.finished && w.transfer == nil && w.phase.ctx.Err() == nil {
		w.transfer = t
		w.phase.dirs[w.direction].active++
	}
}

func (t *appleTransfer) finish() {
	w := t.worker
	p := w.phase
	p.mu.Lock()
	defer p.mu.Unlock()
	t.finished = true
	if w.transfer == t {
		w.transfer = nil
		d := &p.dirs[w.direction]
		d.active--
		if d.active == 0 {
			d.epoch++
		}
	}
}

func (w *appleWorker) download(ctx context.Context, u *url.URL, buffer []byte, t *appleTransfer) (bool, error) {
	p := w.phase
	kind := appleRequestDownload
	if p.opts.lite || p.opts.liteDownload {
		kind = appleRequestLiteDownload
	}
	resp, err := w.conn.request(ctx, http.MethodGet, u, nil, 0, kind)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	defer t.finish()
	d := &p.dirs[appleDownload]
	var total int64
	for {
		// Reserve a read outside the lock, then return any unused quota.
		p.mu.Lock()
		for d.remaining == 0 && ctx.Err() == nil {
			if p.quota == nil {
				p.quota = make(chan struct{})
			}
			quota := p.quota
			p.mu.Unlock()
			select {
			case <-quota:
			case <-ctx.Done():
			}
			p.mu.Lock()
		}
		if ctx.Err() != nil {
			p.mu.Unlock()
			if total > 0 && p.ctx.Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return true, nil
			}
			return false, appleNetworkError("download body read", ctx.Err())
		}
		reserved := min(d.remaining, int64(len(buffer)))
		d.remaining -= reserved
		p.mu.Unlock()

		n, readErr := resp.Body.Read(buffer[:reserved])
		p.mu.Lock()
		d.remaining += reserved - int64(n)
		total += int64(n)
		if p.ctx.Err() == nil {
			if n > 0 {
				d.payload += int64(n)
				t.startLocked()
			}
			if readErr == io.EOF && total > 0 {
				d.transfers++
			}
			if d.payload == p.cfg.downloadCap {
				p.stopLocked()
			}
		}
		if p.quota != nil {
			close(p.quota)
			p.quota = nil
		}
		p.mu.Unlock()
		if readErr == io.EOF {
			if total == 0 {
				return false, errors.New("empty download body")
			}
			return true, nil
		}
		if readErr != nil {
			if total > 0 && p.ctx.Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return true, nil
			}
			return false, appleNetworkError("download body read", readErr)
		}
	}
}

type appleUploadBody struct {
	reader   *bytes.Reader
	transfer *appleTransfer
}

func (body appleUploadBody) Read(buf []byte) (int, error) {
	n, err := body.reader.Read(buf)
	if n > 0 && body.reader.Size()-int64(body.reader.Len()) == int64(n) {
		p := body.transfer.worker.phase
		p.mu.Lock()
		body.transfer.startLocked()
		p.mu.Unlock()
	}
	return n, err
}

func (w *appleWorker) upload(ctx context.Context, u *url.URL, payload []byte, t *appleTransfer) (more bool, err error) {
	p := w.phase
	d := &p.dirs[appleUpload]
	p.mu.Lock()
	size := min(d.remaining, int64(len(payload)), w.uploadSize)
	if size == 0 || ctx.Err() != nil {
		p.mu.Unlock()
		return false, nil
	}
	d.remaining -= size
	d.scheduled += size
	d.pending++
	p.mu.Unlock()
	started := time.Now()
	var resp *http.Response
	defer func() {
		if resp != nil {
			_ = resp.Body.Close()
		}
	}()

	defer func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		d.pending--
		if err == nil && p.ctx.Err() == nil {
			d.payload += size
			d.transfers++
		}
		if err != nil && p.ctx.Err() == nil && d.err == nil {
			d.err = err
		}
		if d.remaining == 0 && d.pending == 0 {
			p.stopLocked()
		}
	}()

	written := make(chan error, 1)
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) {
		t.finish()
		written <- info.Err
	}})
	resp, err = w.conn.request(ctx, http.MethodPost, u, appleUploadBody{bytes.NewReader(payload[:size]), t}, size, appleRequestDefault)
	if err != nil {
		return false, err
	}
	// A 2xx response can arrive before the request body is written.
	select {
	case err := <-written:
		if err != nil {
			return false, appleNetworkError("upload body write", err)
		}
		if time.Since(started) < appleProbeInterval {
			w.uploadSize = min(2*w.uploadSize, applePostSize)
		}
		return true, nil
	case <-ctx.Done():
		return false, appleNetworkError("upload acknowledgment", ctx.Err())
	}
}

func appleProbe(ctx context.Context, conn appleConn, u *url.URL) error {
	resp, err := conn.request(ctx, http.MethodGet, u, nil, 0, appleRequestProbe)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	n, err := io.Copy(io.Discard, io.LimitReader(resp.Body, appleProbeLimit+1))
	if err != nil {
		return appleNetworkError("probe body read", err)
	}
	if n == 0 || n > appleProbeLimit {
		return errors.New("invalid probe response size")
	}
	return nil
}

func (cfg appleRunConfig) smallProbe(ctx context.Context, urls appleEndpoints, protocol string, includeSetup bool) (float64, error) {
	start := time.Now()
	conn, err := cfg.dial(ctx, urls.small, urls.edge, protocol)
	if err != nil {
		return 0, appleNetworkError(protocol+" probe connection", err)
	}
	defer conn.close()
	if !includeSetup {
		start = time.Now()
	}
	if err := appleProbe(ctx, conn, urls.small); err != nil {
		return 0, err
	}
	return appleMillis(time.Since(start)), nil
}

func (p *applePhase) probePairs(selected [appleDirections]bool) (pairs [][2]float64) {
	for waitContext(p.ctx, appleProbeInterval) {
		if pair, ok := p.probePair(selected); ok {
			pairs = append(pairs, pair)
		}
	}
	return pairs
}

func (p *applePhase) probePair(selected [appleDirections]bool) ([2]float64, bool) {
	var epoch [appleDirections]uint64
	p.mu.Lock()
	for i, enabled := range selected {
		if enabled && p.dirs[i].active == 0 {
			p.mu.Unlock()
			return [2]float64{}, false
		}
		epoch[i] = p.dirs[i].epoch
	}
	var target *appleTransfer
	for range p.workers {
		w := p.workers[p.nextProbe]
		p.nextProbe = (p.nextProbe + 1) % len(p.workers)
		if w.transfer != nil {
			target = w.transfer
			break
		}
	}
	p.mu.Unlock()
	if target == nil {
		return [2]float64{}, false
	}

	ctx, cancel := context.WithTimeout(p.ctx, p.opts.timeout)
	defer cancel()
	cold := make(chan float64, 1)
	go func() {
		ms, _ := p.cfg.smallProbe(ctx, p.urls, p.opts.protocol, true)
		cold <- ms
	}()
	var warmOverlapped bool
	warmCtx := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteHeaders: func() {
		p.mu.Lock()
		warmOverlapped = target.worker.transfer != nil
		p.mu.Unlock()
	}})
	start := time.Now()
	err := appleProbe(warmCtx, target.worker.conn, p.urls.small)
	warm := appleMillis(time.Since(start))
	foreign := <-cold

	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil || !finitePositive(foreign) || !finitePositive(warm) || p.ctx.Err() != nil || !warmOverlapped {
		return [2]float64{}, false
	}
	for i, enabled := range selected {
		if enabled && p.dirs[i].epoch != epoch[i] {
			return [2]float64{}, false
		}
	}
	return [2]float64{foreign, warm}, true
}

func appleRPM(pairs [][2]float64) float64 {
	if len(pairs) < 2 {
		return 0
	}
	var combined float64
	for i := range 2 {
		values := make([]float64, 0, len(pairs))
		for _, pair := range pairs {
			values = append(values, pair[i])
		}
		sort.Float64s(values)
		values = values[:len(values)-len(values)/20]
		var sum float64
		for _, ms := range values {
			sum += ms
		}
		combined += 60000 * float64(len(values)) / sum
	}
	return combined / 2
}

func appleMillis(d time.Duration) float64 {
	return float64(d) / float64(time.Millisecond)
}
