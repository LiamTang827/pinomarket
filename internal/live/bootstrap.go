package live

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/LiamTang827/pinomarket/internal/consensus"
	"github.com/LiamTang827/pinomarket/threshold"
	"github.com/ethereum/go-ethereum/crypto"
)

type InitOptions struct {
	Nodes, Threshold, QueueCapacity, ServiceCapacity, BasePort, APIPort int
	WindowBlocks                                                        int64
	BlockInterval                                                       time.Duration
	Ordering                                                            string
	Ingress                                                             string
	EVM                                                                 bool
	Aion                                                                *AionPolicy
	Listing                                                             string
	PriceCents                                                          int64
}

func InitNetwork(dir string, o InitOptions) (Manifest, error) {
	return initNetwork(dir, o, nil)
}

func initNetwork(dir string, o InitOptions, hosts []consensus.ValidatorHost) (Manifest, error) {
	policy := Policy{Ordering: o.Ordering, Ingress: o.Ingress, Aion: o.Aion, EVM: o.EVM, Listing: o.Listing, PriceCents: o.PriceCents}
	if err := policy.validateOffer(); err != nil {
		return Manifest{}, err
	}
	if err := policy.validateOrdering(); err != nil {
		return Manifest{}, err
	}
	if o.Ingress != "" && o.Ingress != IngressSoftware {
		return Manifest{}, errors.New("unsupported ingress backend: use software for simulation")
	}
	if o.Nodes < 4 || o.Nodes > 10 || o.APIPort < 1024 || o.APIPort > 65535-(o.Nodes-1) {
		return Manifest{}, errors.New("invalid local network size/ports")
	}
	entries, err := os.ReadDir(dir)
	if err == nil && len(entries) > 0 {
		return Manifest{}, errors.New("network directory already contains files")
	}
	if err != nil && !os.IsNotExist(err) {
		return Manifest{}, err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return Manifest{}, err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return Manifest{}, err
	}
	nonce := make([]byte, 12)
	if _, err = rand.Read(nonce); err != nil {
		return Manifest{}, err
	}
	session := "pinocchio-" + hex.EncodeToString(nonce)
	cometRoot := filepath.Join(dir, "consensus")
	if hosts != nil {
		cometRoot = filepath.Join(dir, "validators")
	}
	infos, err := consensus.InitWithOptions(cometRoot, consensus.Options{Validators: o.Nodes, Hosts: hosts, ChainID: session, BasePort: o.BasePort, BlockInterval: o.BlockInterval})
	if err != nil {
		return Manifest{}, err
	}
	// Actual per-party DKG algebra; initialization relays ceremony messages locally.
	// This provisioning utility is not a deployed authenticated DKG network.
	public, shares, err := threshold.RunLocalDKG(1, o.Nodes, o.Threshold)
	if err != nil {
		return Manifest{}, err
	}
	f := (o.Nodes - 1) / 3
	policy.Nodes, policy.Faults, policy.Quorum, policy.Threshold = o.Nodes, f, o.Nodes-f, o.Threshold
	policy.QueueCapacity, policy.ServiceCapacity, policy.WindowBlocks = o.QueueCapacity, o.ServiceCapacity, o.WindowBlocks
	m := Manifest{Version: Domain, Session: session, Policy: policy, Users: map[string][]byte{}, Crypto: public}
	private := make([]ed25519.PrivateKey, o.Nodes)
	ingressPrivate := make([]ed25519.PrivateKey, o.Nodes)
	evmPrivate := make([][]byte, o.Nodes)
	for i, info := range infos {
		pub, key, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			return Manifest{}, e
		}
		private[i] = key
		name, host := fmt.Sprintf("node-%d", i+1), "127.0.0.1"
		if hosts != nil {
			name, host = hosts[i].Name, hosts[i].IP.String()
		}
		m.Peers = append(m.Peers, Peer{ID: name, Index: i, API: fmt.Sprintf("http://%s:%d", host, o.APIPort+i), RPC: info.RPCAddress, Key: pub, ValidatorKey: info.ValidatorPublicKey})
		if o.EVM {
			key, err := crypto.GenerateKey()
			if err != nil {
				return Manifest{}, err
			}
			evmPrivate[i] = crypto.FromECDSA(key)
			m.Peers[i].EVMAddress = crypto.PubkeyToAddress(key.PublicKey).Hex()
		}
		if o.Ingress == IngressSoftware {
			ingressPub, ingressKey, e := ed25519.GenerateKey(rand.Reader)
			if e != nil {
				return Manifest{}, e
			}
			m.Peers[i].IngressKey, ingressPrivate[i] = ingressPub, ingressKey
		}
	}
	owners := []string{"alice", "bob", "carol", "seller"}
	for _, owner := range owners {
		pub, key, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			return Manifest{}, e
		}
		m.Users[owner] = pub
		clientDir := dir
		if hosts != nil {
			clientDir = filepath.Join(dir, "clients", owner)
		}
		if e = AtomicJSON(filepath.Join(clientDir, "wallets", owner+".json"), []byte(key)); e != nil {
			return Manifest{}, e
		}
	}
	m.Context = m.ContextID()
	if err = m.Validate(); err != nil {
		return Manifest{}, err
	}
	publicDir := dir
	if hosts != nil {
		publicDir = filepath.Join(dir, "public")
		for _, owner := range owners {
			if err := AtomicJSON(filepath.Join(dir, "clients", owner, "manifest.json"), m); err != nil {
				return Manifest{}, err
			}
		}
	}
	if err = AtomicJSON(filepath.Join(publicDir, "manifest.json"), m); err != nil {
		return Manifest{}, err
	}
	for i, info := range infos {
		cfg := NodeConfig{PrivateLAN: hosts != nil, Manifest: m, Index: i, CometDir: info.Dir, Private: private[i], Share: shares[i], IngressPrivate: ingressPrivate[i], EVMPrivate: evmPrivate[i]}
		path := filepath.Join(dir, fmt.Sprintf("node%d.json", i))
		if hosts != nil {
			path = filepath.Join(filepath.Dir(info.Dir), "node.json")
			cfg.CometDir = "comet"
		}
		if err = AtomicJSON(path, cfg); err != nil {
			return Manifest{}, err
		}
	}
	if hosts != nil {
		groupGenesis, err := os.ReadFile(filepath.Join(infos[0].Dir, "config", "genesis.json"))
		if err != nil {
			return Manifest{}, err
		}
		if err := os.WriteFile(filepath.Join(publicDir, "genesis.json"), groupGenesis, 0600); err != nil {
			return Manifest{}, err
		}
	}
	return m, nil
}
func ReadJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
func LoadManifest(dir string) (Manifest, error) {
	var m Manifest
	if err := ReadJSON(filepath.Join(dir, "manifest.json"), &m); err != nil {
		return m, err
	}
	return m, m.Validate()
}

// LoadNodeConfig resolves a portable node bundle's Comet home relative to the
// config file. Existing absolute paths from local network init work unchanged.
func LoadNodeConfig(path string) (NodeConfig, error) {
	var cfg NodeConfig
	if err := ReadJSON(path, &cfg); err != nil {
		return cfg, err
	}
	if cfg.CometDir != "" && !filepath.IsAbs(cfg.CometDir) {
		dir, err := filepath.Abs(filepath.Join(filepath.Dir(path), cfg.CometDir))
		if err != nil {
			return cfg, err
		}
		cfg.CometDir = dir
	}
	return cfg, nil
}
