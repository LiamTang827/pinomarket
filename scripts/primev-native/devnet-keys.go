//go:build ignore

package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log"
	"os"

	"github.com/cloudflare/circl/sign/bls"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	libcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

type identity struct {
	Private  string
	Address  string
	Peer     string
	BLSPub   string
	BLSProof string
}

func main() {
	if len(os.Args) == 5 && os.Args[1] == "--verify" {
		if !common.IsHexAddress(os.Args[2]) {
			log.Fatal("invalid provider address")
		}
		raw, err := hex.DecodeString(os.Args[3])
		if err != nil {
			log.Fatal(err)
		}
		encodedProof, err := hex.DecodeString(os.Args[4])
		if err != nil {
			log.Fatal(err)
		}
		var pub bls.PublicKey[bls.G1]
		if err := pub.UnmarshalBinary(raw); err != nil {
			log.Fatal(err)
		}
		if !bls.Verify(&pub, crypto.Keccak256(common.HexToAddress(os.Args[2]).Bytes()), encodedProof) {
			log.Fatal("invalid provider BLS proof")
		}
		return
	}
	keys := map[string]identity{}
	for _, name := range os.Args[1:] {
		key, err := crypto.GenerateKey()
		if err != nil {
			log.Fatal(err)
		}
		raw := crypto.FromECDSA(key)
		p2p, err := libcrypto.UnmarshalSecp256k1PrivateKey(raw)
		if err != nil {
			log.Fatal(err)
		}
		id, err := peer.IDFromPrivateKey(p2p)
		if err != nil {
			log.Fatal(err)
		}
		address := crypto.PubkeyToAddress(key.PublicKey)
		value := identity{Private: hex.EncodeToString(raw), Address: address.Hex(), Peer: id.String()}
		if name != "admin" && name != "bidder" && name != "bootnode" {
			ikm := make([]byte, 32)
			if _, err := rand.Read(ikm); err != nil {
				log.Fatal(err)
			}
			blsKey, err := bls.KeyGen[bls.G1](ikm, nil, nil)
			if err != nil {
				log.Fatal(err)
			}
			pub, err := blsKey.PublicKey().MarshalBinary()
			if err != nil {
				log.Fatal(err)
			}
			value.BLSPub = hex.EncodeToString(pub)
			value.BLSProof = hex.EncodeToString(bls.Sign(blsKey, crypto.Keccak256(address.Bytes())))
		}
		keys[name] = value
	}
	if err := json.NewEncoder(os.Stdout).Encode(keys); err != nil {
		log.Fatal(err)
	}
}
