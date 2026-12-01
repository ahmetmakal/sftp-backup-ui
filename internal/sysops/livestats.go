package sysops

import (
	"bufio"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ahmetmakal/sftp-backup-ui/internal/models"
)

// LiveStats is a point-in-time throughput reading taken over a short window:
// NIC traffic plus a per-user write rate.
type LiveStats struct {
	Net *models.NetStats
	// WriteBps is keyed by username and holds bytes/s that user's processes
	// (sftp-server, rsync, ...) are writing.
	WriteBps map[string]float64
}

// SampleLive reads the NIC counters, every regular-user process's write
// counter and each NFS connection's received-byte counter, waits window, reads them again and turns the deltas into rates.
// linkBps overrides the NIC-reported link speed when > 0 (virtual NICs often
// report a speed that has nothing to do with the real uplink). No history is
// kept; each call is an independent measurement.
//
// Per-process wchar is used instead of XFS quota deltas because XFS accounts
// blocks in large preallocation steps, which makes a 1s window read 0 most of
// the time. NFS writes are done by kernel threads, so those are attributed
// through the per-client TCP byte counters and the client IPs in nfsExportsDir.
func SampleLive(window time.Duration, linkBps float64, nfsExportsDir string) *LiveStats {
	iface := defaultInterface()

	first, t1 := snapshot(iface)
	time.Sleep(window)
	second, t2 := snapshot(iface)

	nfsUsers := nfsClientOwners(nfsExportsDir)
	secs := t2.Sub(t1).Seconds()

	stats := &LiveStats{WriteBps: make(map[string]float64)}
	if secs <= 0 {
		return stats
	}

	if iface != "" && first.net != nil && second.net != nil {
		link := linkBps
		if link <= 0 {
			link = linkSpeedBps(iface)
		}
		stats.Net = &models.NetStats{
			Interface: iface,
			RxBps:     delta(second.net[0], first.net[0]) / secs,
			TxBps:     delta(second.net[1], first.net[1]) / secs,
			LinkBps:   link,
		}
	}

	names := make(map[uint32]string)
	for pid, after := range second.procs {
		before, ok := first.procs[pid]
		if !ok || before.uid != after.uid {
			continue
		}
		name, ok := names[after.uid]
		if !ok {
			if u, err := user.LookupId(strconv.FormatUint(uint64(after.uid), 10)); err == nil {
				name = u.Username
			}
			names[after.uid] = name
		}
		if name == "" {
			continue
		}
		stats.WriteBps[name] += delta(after.wchar, before.wchar) / secs
	}

	for conn, after := range second.nfs {
		before, ok := first.nfs[conn]
		if !ok {
			continue
		}
		if name := ownerOf(nfsUsers, conn.ip); name != "" {
			stats.WriteBps[name] += delta(after, before) / secs
		}
	}
	return stats
}

type nfsConn struct{ ip, port string }

type procIO struct {
	uid   uint32
	wchar uint64
}

type snap struct {
	net   *[2]uint64 // rx, tx bytes
	procs map[int]procIO
	nfs   map[nfsConn]uint64 // bytes received per established NFS connection
}

func snapshot(iface string) (snap, time.Time) {
	s := snap{procs: make(map[int]procIO), nfs: readNFSConns()}
	if iface != "" {
		if rx, tx, ok := readNetDev(iface); ok {
			s.net = &[2]uint64{rx, tx}
		}
	}

	dirs, _ := filepath.Glob("/proc/[0-9]*")
	for _, dir := range dirs {
		pid, err := strconv.Atoi(filepath.Base(dir))
		if err != nil {
			continue
		}
		info, err := os.Stat(dir)
		if err != nil {
			continue
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || st.Uid < 1000 {
			continue // system accounts and root: backup users are regular users
		}
		b, err := os.ReadFile(dir + "/io")
		if err != nil {
			continue
		}
		for line := range strings.SplitSeq(string(b), "\n") {
			if v, found := strings.CutPrefix(line, "wchar: "); found {
				if w, err := strconv.ParseUint(strings.TrimSpace(v), 10, 64); err == nil {
					s.procs[pid] = procIO{uid: st.Uid, wchar: w}
				}
				break
			}
		}
	}
	return s, time.Now()
}

func delta(after, before uint64) float64 {
	if after < before {
		return 0
	}
	return float64(after - before)
}

// defaultInterface returns the NIC carrying the default route.
func defaultInterface() string {
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return ""
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Scan() // header
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 2 && fields[1] == "00000000" {
			return fields[0]
		}
	}
	return ""
}

func readNetDev(iface string) (rx, tx uint64, ok bool) {
	f, err := os.Open("/proc/net/dev")
	if err != nil {
		return 0, 0, false
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		name, rest, found := strings.Cut(scanner.Text(), ":")
		if !found || strings.TrimSpace(name) != iface {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) < 9 {
			return 0, 0, false
		}
		rx, err1 := strconv.ParseUint(fields[0], 10, 64)
		tx, err2 := strconv.ParseUint(fields[8], 10, 64)
		return rx, tx, err1 == nil && err2 == nil
	}
	return 0, 0, false
}

// linkSpeedBps returns the NIC's negotiated speed in bits/s, 0 if unknown
// (virtual NICs sometimes report -1).
func linkSpeedBps(iface string) float64 {
	b, err := os.ReadFile("/sys/class/net/" + iface + "/speed")
	if err != nil {
		return 0
	}
	mbit, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
	if err != nil || mbit <= 0 {
		return 0
	}
	return mbit * 1e6
}

// readNFSConns returns bytes_received for every established connection to the
// NFS port, keyed by peer address.
func readNFSConns() map[nfsConn]uint64 {
	out, err := exec.Command("ss", "-tinH", "state", "established", "( sport = :2049 )").Output()
	if err != nil {
		return nil
	}
	conns := make(map[nfsConn]uint64)
	var cur nfsConn
	for line := range strings.SplitSeq(string(out), "\n") {
		if line == "" {
			continue
		}
		if line[0] != ' ' && line[0] != '\t' { // "Recv-Q Send-Q Local Peer" line
			fields := strings.Fields(line)
			if len(fields) < 4 {
				cur = nfsConn{}
				continue
			}
			host, port, err := net.SplitHostPort(fields[3])
			if err != nil {
				cur = nfsConn{}
				continue
			}
			cur = nfsConn{ip: host, port: port}
			continue
		}
		if cur.ip == "" {
			continue
		}
		for f := range strings.FieldsSeq(line) {
			if v, ok := strings.CutPrefix(f, "bytes_received:"); ok {
				if n, err := strconv.ParseUint(v, 10, 64); err == nil {
					conns[cur] = n
				}
				break
			}
		}
	}
	return conns
}

// nfsClientOwners maps each client IP/CIDR in the managed exports files to the
// username that owns the export.
func nfsClientOwners(exportsDir string) map[string]string {
	files, _ := filepath.Glob(filepath.Join(exportsDir, "*.exports"))
	owners := make(map[string]string)
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".exports")
		if ok, ips := IsNFSEnabled(exportsDir, name); ok {
			for _, ip := range ips {
				owners[ip] = name
			}
		}
	}
	return owners
}

func ownerOf(owners map[string]string, ip string) string {
	if name, ok := owners[ip]; ok {
		return name
	}
	addr := net.ParseIP(ip)
	if addr == nil {
		return ""
	}
	for entry, name := range owners {
		if _, cidr, err := net.ParseCIDR(entry); err == nil && cidr.Contains(addr) {
			return name
		}
	}
	return ""
}
