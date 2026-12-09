package live

import (
	"bytes"
	"crypto/ed25519"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/LiamTang827/pinomarket/internal/consensus"
	"github.com/cometbft/cometbft/p2p"
	"github.com/cometbft/cometbft/privval"
)

const pilotTestHosts = "north=10.0.0.1,south=10.0.0.2,east=172.16.0.3,west=192.168.0.4,central=127.0.0.1"

func requirePilotFiles(t *testing.T, root string, expected ...string) {
	t.Helper()
	var names []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		relative, err := filepath.Rel(root, path)
		if err == nil {
			names = append(names, filepath.ToSlash(relative))
		}
		return err
	})
	sort.Strings(expected)
	if err != nil || strings.Join(names, ",") != strings.Join(expected, ",") {
		t.Fatalf("files in %s: got %v, want %v, err %v", root, names, expected, err)
	}
}

func TestPilotRelocatablePrivateBundles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pilot")
	args := []string{"-dir", dir, "-validators", pilotTestHosts, "-ordering", "aion", "-ingress", "software"}
	if err := RunPilotInitCLI(args); err != nil {
		t.Fatal(err)
	}
	if err := RunPilotInitCLI(args); err == nil {
		t.Fatal("replaced existing pilot")
	}
	public := filepath.Join(dir, "public")
	requirePilotFiles(t, public, "genesis.json", "manifest.json")
	m, err := LoadManifest(public)
	if err != nil {
		t.Fatal(err)
	}
	if m.Policy.Ordering != OrderingAion || m.Policy.Quorum != 4 || m.Policy.Threshold != 3 {
		t.Fatal("wrong pilot policy")
	}
	genesis, err := os.ReadFile(filepath.Join(public, "genesis.json"))
	if err != nil {
		t.Fatal(err)
	}
	var p2pEndpoints []string
	peerLists := make([]string, len(m.Peers))
	for i, pair := range strings.Split(pilotTestHosts, ",") {
		name, host, _ := strings.Cut(pair, "=")
		peer := m.Peers[i]
		if peer.ID != name || peer.API != fmt.Sprintf("http://%s:%d", host, 28000+i) ||
			peer.RPC != fmt.Sprintf("http://%s:%d", host, 26657+i*10) {
			t.Fatalf("wrong advertised endpoint for %s", name)
		}

		bundle := filepath.Join(t.TempDir(), name)
		if err := os.Rename(filepath.Join(dir, "validators", name), bundle); err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{"node.json", "comet/config/priv_validator_key.json", "comet/config/node_key.json"} {
			info, err := os.Stat(filepath.Join(bundle, secret))
			if err != nil || info.Mode().Perm()&0077 != 0 {
				t.Fatalf("private node file accessible outside owner: %s (%v)", secret, err)
			}
		}
		requirePilotFiles(t, bundle, "node.json", "comet/config/config.toml", "comet/config/genesis.json",
			"comet/config/node_key.json", "comet/config/priv_validator_key.json", "comet/data/priv_validator_state.json")
		cfg, err := LoadNodeConfig(filepath.Join(bundle, "node.json"))
		if err != nil || cfg.CometDir != filepath.Join(bundle, "comet") || !cfg.PrivateLAN ||
			cfg.Manifest.Context != m.Context || cfg.Share.Index != i || cfg.Share.ConfigID != m.Crypto.ID ||
			cfg.Index != i || !bytes.Equal(ed25519.PrivateKey(cfg.Private).Public().(ed25519.PublicKey), peer.Key) ||
			!bytes.Equal(ed25519.PrivateKey(cfg.IngressPrivate).Public().(ed25519.PublicKey), peer.IngressKey) {
			t.Fatalf("incorrect relocated node bundle %s: %v", name, err)
		}
		conf, err := consensus.LoadConfig(cfg.CometDir)
		if err != nil {
			t.Fatal(err)
		}
		p2pAddr := fmt.Sprintf("%s:%d", host, 26656+i*10)
		if conf.Moniker != name || conf.P2P.ListenAddress != "tcp://"+p2pAddr ||
			conf.P2P.ExternalAddress != p2pAddr || conf.RPC.ListenAddress != strings.Replace(peer.RPC, "http:", "tcp:", 1) {
			t.Fatal("incorrect CometBFT config for " + name)
		}
		ownGenesis, err := os.ReadFile(conf.GenesisFile())
		if err != nil || !bytes.Equal(ownGenesis, genesis) {
			t.Fatal("wrong genesis for " + name)
		}
		pv := privval.LoadFilePV(conf.PrivValidatorKeyFile(), conf.PrivValidatorStateFile())
		pub, err := pv.GetPubKey()
		if err != nil || !bytes.Equal(peer.ValidatorKey, pub.Bytes()) || pv.LastSignState.Height != 0 {
			t.Fatalf("incorrect genesis signing key or state for %s", name)
		}
		key, err := p2p.LoadNodeKey(conf.NodeKeyFile())
		if err != nil {
			t.Fatal(err)
		}
		peerLists[i] = conf.P2P.PersistentPeers
		p2pEndpoints = append(p2pEndpoints, string(key.ID())+"@"+p2pAddr)
	}
	for i, peers := range peerLists {
		var expected []string
		for j, endpoint := range p2pEndpoints {
			if i != j {
				expected = append(expected, endpoint)
			}
		}
		if strings.Join(expected, ",") != peers {
			t.Fatalf("wrong persistent peers for validator %d", i)
		}
	}
	for owner, pub := range m.Users {
		client := filepath.Join(dir, "clients", owner)
		requirePilotFiles(t, client, "manifest.json", "wallets/"+owner+".json")
		manifest, err := LoadManifest(client)
		if err != nil || manifest.Context != m.Context {
			t.Fatalf("wallet has inconsistent network: %v", err)
		}
		var key ed25519.PrivateKey
		if err := ReadJSON(filepath.Join(client, "wallets", owner+".json"), &key); err != nil || !bytes.Equal(key.Public().(ed25519.PublicKey), pub) {
			t.Fatalf("incorrect client key: %s", owner)
		}
	}
}

func TestPilotRequiresFreshDirectoryAndExplicitPrivateAddresses(t *testing.T) {
	parent := t.TempDir()
	dest := filepath.Join(parent, "reserved")
	if err := os.Mkdir(dest, 0700); err != nil {
		t.Fatal(err)
	}
	if err := RunPilotInitCLI([]string{"-dir", dest, "-validators", pilotTestHosts}); err == nil {
		t.Fatal("reused existing empty directory")
	}
	for _, spec := range []string{"", strings.Replace(pilotTestHosts, "10.0.0.1", "0.0.0.0", 1),
		strings.Replace(pilotTestHosts, "10.0.0.1", "8.8.8.8", 1), strings.Replace(pilotTestHosts, "north", "../north", 1),
		strings.Replace(pilotTestHosts, "north", "south", 1)} {
		if err := RunPilotInitCLI([]string{"-dir", filepath.Join(parent, "bad"), "-validators", spec}); err == nil {
			t.Fatalf("accepted %q", spec)
		}
	}
	if err := RunPilotInitCLI([]string{"-dir", filepath.Join(parent, "bad"), "-validators", pilotTestHosts, "-api-port", "26657"}); err == nil {
		t.Fatal("allowed API/RPC collision")
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 1 || entries[0].Name() != "reserved" {
		t.Fatalf("failed init left partial files: %v, error %v", entries, err)
	}
	for _, host := range []string{"https://10.0.0.1:80", "http://0.0.0.0:80", "http://1.1.1.1:80", "http://[fd00::1]:80"} {
		if _, err := nodeAddress(host, true); err == nil {
			t.Fatalf("invalid pilot network endpoint accepted: %q", host)
		}
	}
	if _, err := nodeAddress("http://10.0.0.1:80", false); err == nil {
		t.Fatal("local-only demo accepted LAN address")
	}
	if _, err := nodeAddress("http://10.0.0.1:80", true); err != nil {
		t.Fatal(err)
	}
}

func TestPilotFourGenesisMembers(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pilot")
	hosts := strings.TrimSuffix(pilotTestHosts, ",central=127.0.0.1")
	args := []string{"-dir", dir, "-validators", hosts, "-threshold", "2"}
	if err := RunPilotInitCLI(args); err != nil {
		t.Fatal(err)
	}
	m, err := LoadManifest(filepath.Join(dir, "public"))
	if err != nil || m.Policy.Nodes != 4 || m.Policy.Quorum != 3 || m.Policy.Threshold != 2 {
		t.Fatalf("unexpected four-operator policy: %+v %v", m.Policy, err)
	}
}
