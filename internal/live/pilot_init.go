package live

import (
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/LiamTang827/pinomarket/internal/consensus"
)

// RunPilotInitCLI provisions one fresh network with a fixed genesis validator set. It never
// imports or exports existing chain state or regenerates keys for a running chain.
func RunPilotInitCLI(args []string) error {
	fs := flag.NewFlagSet("network pilot-init", flag.ContinueOnError)
	dir := fs.String("dir", "", "new private destination directory (required)")
	validators := fs.String("validators", "", "4 to 10 comma-separated name=IPv4 entries in genesis order; RFC1918 LAN/VPN or loopback")
	o := InitOptions{QueueCapacity: 30, ServiceCapacity: 2}
	fs.IntVar(&o.Threshold, "threshold", 0, "decryption threshold (default: simple majority)")
	fs.IntVar(&o.BasePort, "base-port", 26656, "first P2P port (RPC=base+1, next validator+10)")
	fs.IntVar(&o.APIPort, "api-port", 28000, "first validator HTTP port (next validator+1)")
	fs.Int64Var(&o.WindowBlocks, "window-blocks", 30, "admission window in consensus blocks")
	fs.DurationVar(&o.BlockInterval, "block-interval", 500*time.Millisecond, "minimum block commit interval")
	fs.StringVar(&o.Ordering, "ordering", OrderingIdentity, "identity or aion")
	fs.StringVar(&o.Ingress, "ingress", "", "software for simulated protected ingress")
	fs.StringVar(&o.Listing, "listing", "", "optional single YES listing slug, requires -price")
	fs.Int64Var(&o.PriceCents, "price", 0, "fixed YES price in cents (1..99), requires -listing")
	var aion AionPolicy
	fs.Int64Var(&aion.ClockSkewMS, "clock-skew-ms", 5, "aion: assumed clock skew bound in milliseconds")
	fs.Int64Var(&aion.DelayVariationMS, "delay-variation-ms", 75, "aion: assumed delay variation bound in milliseconds")
	fs.Int64Var(&aion.MaxDelayMS, "max-calibrated-delay-ms", 1000, "aion: maximum delay estimate in milliseconds")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || strings.TrimSpace(*dir) == "" {
		return errors.New("pilot-init requires -dir NEW_DIRECTORY and -validators name=IPv4,... (flags only)")
	}
	var customOffer bool
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "listing" || f.Name == "price" {
			customOffer = true
		}
	})
	if customOffer && (o.Listing == "" || o.PriceCents == 0) {
		return errors.New("specify -listing and -price together or omit both")
	}
	if o.Ordering == OrderingAion {
		o.Aion = &aion
	}
	o.Nodes = len(strings.Split(*validators, ","))
	if o.Nodes < 4 || o.Nodes > 10 {
		return errors.New("provide 4 to 10 named validators")
	}
	if o.Threshold == 0 {
		o.Threshold = o.Nodes/2 + 1
	}
	faults := (o.Nodes - 1) / 3
	if o.Threshold <= faults || o.Threshold > o.Nodes-faults {
		return fmt.Errorf("decryption threshold must be in %d..%d for %d validators", faults+1, o.Nodes-faults, o.Nodes)
	}
	hosts, err := pilotHosts(*validators, o)
	if err != nil {
		return err
	}
	dirPath, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(dirPath); err == nil {
		return fmt.Errorf("pilot destination already exists: %s", dirPath)
	} else if !os.IsNotExist(err) {
		return err
	}

	parent := filepath.Dir(dirPath)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	// Publish completed bundles together; all private files are generated
	// directly in their owner's bundle inside this fresh 0700 directory.
	stage, err := os.MkdirTemp(parent, ".pilot-init-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	m, err := initNetwork(stage, o, hosts)
	if err != nil {
		return err
	}
	// A competing initialization can publish only a non-empty directory,
	// which cannot be replaced by this rename.
	if err := os.Rename(stage, dirPath); err != nil {
		return fmt.Errorf("publish pilot bundles: %w", err)
	}
	fmt.Printf("Initialized pilot %s (quorum %d, decryption threshold %d).\nPublic manifest and genesis: %s\nPrivate validator and client bundles: %s and %s\n", m.Session, m.Policy.Quorum, m.Policy.Threshold, filepath.Join(dirPath, "public"), filepath.Join(dirPath, "validators"), filepath.Join(dirPath, "clients"))
	return nil
}

func pilotHosts(spec string, o InitOptions) ([]consensus.ValidatorHost, error) {
	entries := strings.Split(spec, ",")
	if o.BasePort < 1024 || o.BasePort > 65535-(o.Nodes-1)*10-1 ||
		o.APIPort < 1024 || o.APIPort > 65535-(o.Nodes-1) {
		return nil, errors.New("pilot ports must be in 1024..65535 including validator offsets")
	}
	hosts := make([]consensus.ValidatorHost, len(entries))
	sockets := make(map[netip.AddrPort]bool)
	for i, entry := range entries {
		name, rawIP, ok := strings.Cut(strings.TrimSpace(entry), "=")
		ip, err := netip.ParseAddr(strings.TrimSpace(rawIP))
		if !ok || err != nil || !ip.Is4() || !(ip.IsPrivate() || ip.IsLoopback()) {
			return nil, fmt.Errorf("validator %d needs name=private-IPv4 (loopback allowed)", i+1)
		}
		hosts[i] = consensus.ValidatorHost{Name: strings.TrimSpace(name), IP: ip}
		p2p := o.BasePort + i*10
		for _, port := range []int{p2p, p2p + 1, o.APIPort + i} {
			socket := netip.AddrPortFrom(ip, uint16(port))
			if sockets[socket] {
				return nil, fmt.Errorf("pilot endpoints share %s", socket)
			}
			sockets[socket] = true
		}
	}
	return hosts, nil
}
