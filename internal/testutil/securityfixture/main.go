// securityfixture is a synthetic stdin/stdout peer used only by cross-language
// tests. It is not linked into any product binary or release artifact.
//
// The PQ v4 fixture exposes a dual-signed (Ed25519 + ML-DSA-65) state chain
// with hybrid ML-KEM-768 + X25519 grants. Client implementations use it to
// check their own parser, chain verification, content-key walk and envelope
// origin signatures against the Go implementation.
package main

import (
	"bufio"
	"crypto/ed25519"
	"crypto/mlkem"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"sync"
	"time"

	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/deviceauth"
	"github.com/Lewin671/remote-agent/shared/devicesec"
	"google.golang.org/protobuf/proto"
)

type request struct {
	Op      string
	Account string
	Member  string
	Seed    []byte
	// X and MLKem are the member's X25519 and ML-KEM-768 private keys when the caller already has them.
	X     []byte
	MLKem []byte
	// EdPublic, XPublic and MLKemPublic build a member whose private keys stay with the
	// caller (the pairing joiner); no endpoint or record is kept for it.
	EdPublic    []byte
	XPublic     []byte
	MLKemPublic []byte
	Targets     []string
	Recovery    []byte
	Kind        uint32
	Purpose     uint32
	Header      []byte
	Plain       []byte
	SessionSeed []byte
	Envelope    []byte
	State       []byte
	Domain      []byte
	Genesis     []byte
	States      [][]byte
	Proofs      [][]byte
	Lease       []byte
}
type record struct {
	Lease    []byte   `json:"lease"`
	Version  int      `json:"version"`
	Account  string   `json:"account"`
	Domain   []byte   `json:"domain"`
	Genesis  []byte   `json:"genesis"`
	Member   string   `json:"member"`
	X        []byte   `json:"x"`
	MLKem    []byte   `json:"mlkem"`
	MLKemPub []byte   `json:"mlkem_pub"`
	MLDSA    []byte   `json:"mldsa,omitempty"`
	MLDSAPub []byte   `json:"mldsa_pub,omitempty"`
	States   [][]byte `json:"states"`
	Proofs   [][]byte `json:"proofs"`
}
type response struct {
	Lease    []byte          `json:",omitempty"`
	Record   json.RawMessage `json:",omitempty"`
	Genesis  []byte          `json:",omitempty"`
	State    []byte          `json:",omitempty"`
	States   [][]byte        `json:",omitempty"`
	Proofs   [][]byte        `json:",omitempty"`
	Envelope []byte          `json:",omitempty"`
	Header   []byte          `json:",omitempty"`
	Plain    []byte          `json:",omitempty"`
	Purpose  uint32          `json:",omitempty"`
	Error    string          `json:",omitempty"`
}
type fixture struct {
	mu           sync.Mutex
	account      string
	domain       devicesec.Hash
	phoneEd      ed25519.PrivateKey
	phoneMLDSA   []byte
	phoneMLDSAPb []byte
	recoveryEd   ed25519.PrivateKey
	recoveryPQ   []byte
	recoveryPQPb []byte
	pin          devicesec.Pin
	secret       []byte
	states       []devicesec.State
	proofs       []*devicesec.RecoveryStatement
	mlkemPubs    map[string][]byte
	members      map[string]*member
}
type member struct {
	ed        ed25519.PrivateKey
	x         []byte
	mlkemSeed []byte
	mlkemPub  []byte
	mldsaSeed []byte
	mldsaPub  []byte
	endpoint  *deviceauth.Endpoint
}

func (f *fixture) recordFor(id string) (*record, error) {
	m := f.members[id]
	if m == nil || len(m.x) != 32 || len(m.mlkemSeed) != mlkem.SeedSize {
		return nil, errors.New("unknown synthetic member")
	}
	r := &record{
		Version:  4,
		Account:  f.pin.Account,
		Domain:   f.pin.Domain[:],
		Genesis:  f.pin.Genesis[:],
		Member:   id,
		X:        m.x,
		MLKem:    m.mlkemSeed,
		MLKemPub: m.mlkemPub,
		MLDSA:    m.mldsaSeed,
		MLDSAPub: m.mldsaPub,
	}
	for _, s := range f.states {
		raw, err := s.MarshalBinary()
		if err != nil {
			return nil, err
		}
		r.States = append(r.States, raw)
	}
	for _, p := range f.proofs {
		if p == nil {
			r.Proofs = append(r.Proofs, nil)
			continue
		}
		raw, err := p.MarshalBinary()
		if err != nil {
			return nil, err
		}
		r.Proofs = append(r.Proofs, raw)
	}
	l, err := deviceauth.BuildLeasePQ(f.states[len(f.states)-1], f.phoneEd, f.phoneMLDSA, f.states[len(f.states)-1].Core.IssuedAt)
	if err != nil {
		return nil, err
	}
	r.Lease, _ = l.MarshalBinary()
	return r, nil
}

// add appends one PQ member state. x and mlkemSeed are the member's private keys when the
// fixture holds them; without them the member exists in the chain but has no
// endpoint (a pairing joiner keeps its own keys).
func (f *fixture) add(ed ed25519.PrivateKey, edPub, xpub, x, mlkemPub, mlkemSeed []byte, kind devicesec.Kind) (devicesec.Member, error) {
	m, err := devicesec.NewMemberPQ(edPub, xpub, mlkemPub, kind)
	if err != nil {
		return devicesec.Member{}, err
	}
	newSecret := make([]byte, 32)
	if _, err := rand.Read(newSecret); err != nil {
		return devicesec.Member{}, err
	}
	mlkemPubs := maps.Clone(f.mlkemPubs)
	mlkemPubs[m.ID] = slices.Clone(mlkemPub)
	parent := f.states[len(f.states)-1]
	s, err := deviceauth.BuildPairStatePQ(parent, m, mlkemPubs, f.secret, newSecret, f.phoneEd, f.phoneMLDSA, nowMs())
	if err != nil {
		return devicesec.Member{}, err
	}
	f.states = append(f.states, s)
	f.proofs = append(f.proofs, nil)
	f.secret = newSecret
	f.mlkemPubs = mlkemPubs
	f.members[m.ID] = &member{ed: ed, x: x, mlkemSeed: mlkemSeed, mlkemPub: slices.Clone(mlkemPub)}
	if err := f.refreshEndpoints(); err != nil {
		return devicesec.Member{}, err
	}
	return m, nil
}

// refreshEndpoints rebuilds every retained member's endpoint from the full
// chain, so a state added since it joined is installed before it is used.
func (f *fixture) refreshEndpoints() error {
	for id, m := range f.members {
		if len(m.x) != 32 || len(m.ed) != 64 || len(m.mlkemSeed) != mlkem.SeedSize {
			continue
		}
		current := f.states[len(f.states)-1]
		if _, ok := current.Core.Member(id); !ok {
			continue
		}
		l, err := deviceauth.BuildLeasePQ(current, f.phoneEd, f.phoneMLDSA, current.Core.IssuedAt)
		if err != nil {
			return err
		}
		ep, err := deviceauth.InitEndpointPQ("", f.pin, f.states, f.proofs, id, m.ed.Seed(), m.x, m.mlkemSeed, l)
		if err != nil {
			return err
		}
		m.endpoint = ep
	}
	return nil
}

func (f *fixture) run(q request) (response, error) {
	switch q.Op {
	case "init":
		if f.phoneEd != nil || len(q.Seed) != 32 {
			return response{}, errors.New("invalid synthetic genesis")
		}
		f.account = q.Account
		f.phoneEd = ed25519.NewKeyFromSeed(q.Seed)
		x, xpub, err := deviceauth.NewXKey()
		if err != nil {
			return response{}, err
		}
		mlkemSeed, mlkemPub, err := deviceauth.NewMLKEM768Key()
		if err != nil {
			return response{}, err
		}
		mldsaSeed, mldsaPub, err := deviceauth.NewMLDSA65Key()
		if err != nil {
			return response{}, err
		}
		f.phoneMLDSA, f.phoneMLDSAPb = mldsaSeed, mldsaPub
		m, err := devicesec.NewMemberPQ(f.phoneEd.Public().(ed25519.PublicKey), xpub, mlkemPub, devicesec.Client)
		if err != nil {
			return response{}, err
		}
		if _, err := rand.Read(f.domain[:]); err != nil {
			return response{}, err
		}
		var recPub [32]byte
		if len(q.Recovery) == 32 {
			f.recoveryEd = ed25519.NewKeyFromSeed(q.Recovery)
		} else {
			_, f.recoveryEd, _ = ed25519.GenerateKey(rand.Reader)
		}
		copy(recPub[:], f.recoveryEd.Public().(ed25519.PublicKey))
		f.recoveryPQ, f.recoveryPQPb, err = deviceauth.NewMLDSA65Key()
		if err != nil {
			return response{}, err
		}
		f.secret = make([]byte, 32)
		if _, err := rand.Read(f.secret); err != nil {
			return response{}, err
		}
		g, err := deviceauth.BuildGenesisPQ(f.account, f.domain, m, mlkemPub, recPub, f.recoveryPQPb, f.secret, f.phoneEd, f.phoneMLDSA, f.phoneMLDSAPb, nowMs())
		if err != nil {
			return response{}, err
		}
		f.pin, err = g.Pin()
		if err != nil {
			return response{}, err
		}
		f.states = []devicesec.State{g}
		f.proofs = []*devicesec.RecoveryStatement{nil}
		f.mlkemPubs = map[string][]byte{m.ID: slices.Clone(mlkemPub)}
		l, err := deviceauth.BuildLeasePQ(f.states[len(f.states)-1], f.phoneEd, f.phoneMLDSA, f.states[len(f.states)-1].Core.IssuedAt)
		if err != nil {
			return response{}, err
		}
		endpoint, err := deviceauth.InitEndpointPQ("", f.pin, f.states, f.proofs, m.ID, f.phoneEd.Seed(), x, mlkemSeed, l)
		if err != nil {
			return response{}, err
		}
		f.members = map[string]*member{m.ID: {
			ed: f.phoneEd, x: x, mlkemSeed: mlkemSeed, mlkemPub: mlkemPub,
			mldsaSeed: mldsaSeed, mldsaPub: mldsaPub, endpoint: endpoint,
		}}
		r, err := f.recordFor(m.ID)
		if err != nil {
			return response{}, err
		}
		raw, _ := json.Marshal(r)
		genesis, _ := g.MarshalBinary()
		return response{Record: raw, Genesis: genesis}, nil
	case "enroll":
		if f.phoneEd == nil {
			return response{}, errors.New("missing synthetic authority")
		}
		kind := devicesec.Kind(q.Kind)
		if kind == 0 {
			kind = devicesec.Machine
		}
		if len(q.EdPublic) == 32 {
			if len(q.XPublic) != 32 || len(q.MLKemPublic) != devicesec.MLKEM768PublicKeySize || len(q.Seed) != 0 {
				return response{}, errors.New("external member needs EdPublic, XPublic, and MLKemPublic only")
			}
			if _, err := f.add(nil, q.EdPublic, q.XPublic, nil, q.MLKemPublic, nil, kind); err != nil {
				return response{}, err
			}
			state := f.states[len(f.states)-1]
			sraw, _ := state.MarshalBinary()
			return response{State: sraw}, nil
		}
		if len(q.Seed) != 32 {
			return response{}, errors.New("missing member seed")
		}
		ed := ed25519.NewKeyFromSeed(q.Seed)
		x := q.X
		if len(x) == 0 {
			var err error
			x, _, err = deviceauth.NewXKey()
			if err != nil {
				return response{}, err
			}
		}
		xpub, err := deviceauth.XPublic(x)
		if err != nil {
			return response{}, err
		}
		mlkemSeed := q.MLKem
		var mlkemPub []byte
		if len(mlkemSeed) == mlkem.SeedSize {
			var dk *mlkem.DecapsulationKey768
			dk, err = mlkem.NewDecapsulationKey768(mlkemSeed)
			if err == nil {
				mlkemPub = dk.EncapsulationKey().Bytes()
			}
		} else {
			mlkemSeed, mlkemPub, err = deviceauth.NewMLKEM768Key()
		}
		if err != nil {
			return response{}, err
		}
		m, err := f.add(ed, ed.Public().(ed25519.PublicKey), xpub, x, mlkemPub, mlkemSeed, kind)
		if err != nil {
			return response{}, err
		}
		r, err := f.recordFor(m.ID)
		if err != nil {
			return response{}, err
		}
		raw, _ := json.Marshal(r)
		state := f.states[len(f.states)-1]
		sraw, _ := state.MarshalBinary()
		return response{Record: raw, State: sraw}, nil
	case "remove":
		if f.phoneEd == nil || len(q.Targets) == 0 {
			return response{}, errors.New("missing synthetic authority or targets")
		}
		targets := map[string]bool{}
		for _, id := range q.Targets {
			targets[id] = true
		}
		parent := f.states[len(f.states)-1]
		var members []devicesec.Member
		for _, m := range parent.Core.Members {
			if targets[m.ID] {
				if m.ID == parent.Core.AuthorityID {
					return response{}, errors.New("the authority cannot be removed normally")
				}
				continue
			}
			members = append(members, m)
		}
		if len(members) == len(parent.Core.Members) {
			return response{}, errors.New("no such member")
		}
		removed := append([]string{}, parent.Core.Removed...)
		for id := range targets {
			removed = append(removed, id)
		}
		slices.Sort(removed)
		newSecret := make([]byte, 32)
		if _, err := rand.Read(newSecret); err != nil {
			return response{}, err
		}
		state, err := deviceauth.BuildMembershipStatePQ(parent, members, removed, f.mlkemPubs, f.secret, newSecret, f.phoneEd, f.phoneMLDSA, 1_700_000_000_000)
		if err != nil {
			return response{}, err
		}
		f.states = append(f.states, state)
		f.proofs = append(f.proofs, nil)
		f.secret = newSecret
		if err := f.refreshEndpoints(); err != nil {
			return response{}, err
		}
		raw, err := state.MarshalBinary()
		return response{State: raw}, err
	case "recover":
		if f.phoneEd == nil || len(q.Seed) != 32 {
			return response{}, errors.New("missing synthetic recovery identity")
		}
		ed := ed25519.NewKeyFromSeed(q.Seed)
		x, xpub, err := deviceauth.NewXKey()
		if err != nil {
			return response{}, err
		}
		mlkemSeed, mlkemPub, err := deviceauth.NewMLKEM768Key()
		if err != nil {
			return response{}, err
		}
		mldsaSeed, mldsaPub, err := deviceauth.NewMLDSA65Key()
		if err != nil {
			return response{}, err
		}
		candidate, err := devicesec.NewMemberPQ(ed.Public().(ed25519.PublicKey), xpub, mlkemPub, devicesec.Client)
		if err != nil {
			return response{}, err
		}
		parent := f.states[len(f.states)-1]
		members := []devicesec.Member{candidate}
		for _, m := range parent.Core.Members {
			if m.ID != parent.Core.AuthorityID {
				members = append(members, m)
			}
		}
		secret := make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return response{}, err
		}
		_, nextRecoveryEd, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return response{}, err
		}
		var pub [32]byte
		copy(pub[:], nextRecoveryEd.Public().(ed25519.PublicKey))
		nextRecPQ, nextRecPQPb, err := deviceauth.NewMLDSA65Key()
		if err != nil {
			return response{}, err
		}
		mlkemPubs := maps.Clone(f.mlkemPubs)
		mlkemPubs[candidate.ID] = slices.Clone(mlkemPub)
		state, proof, err := deviceauth.BuildRecoveryPQ(parent, candidate, members, mlkemPubs, secret, ed, mldsaSeed, mldsaPub, f.recoveryEd, f.recoveryPQ, pub, nextRecPQPb, nowMs())
		if err != nil {
			return response{}, err
		}
		f.states = append(f.states, state)
		f.proofs = append(f.proofs, &proof)
		f.secret = secret
		f.mlkemPubs = mlkemPubs
		for _, m := range f.members {
			if m.endpoint != nil {
				if err := m.endpoint.Install([]devicesec.State{state}, []*devicesec.RecoveryStatement{&proof}); err != nil {
					return response{}, err
				}
			}
		}
		l, err := deviceauth.BuildLeasePQ(state, ed, mldsaSeed, state.Core.IssuedAt)
		if err != nil {
			return response{}, err
		}
		endpoint, err := deviceauth.InitEndpointPQ("", f.pin, f.states, f.proofs, candidate.ID, ed.Seed(), x, mlkemSeed, l)
		if err != nil {
			return response{}, err
		}
		f.members[candidate.ID] = &member{
			ed: ed, x: x, mlkemSeed: mlkemSeed, mlkemPub: mlkemPub,
			mldsaSeed: mldsaSeed, mldsaPub: mldsaPub, endpoint: endpoint,
		}
		f.phoneEd = ed
		f.phoneMLDSA = mldsaSeed
		f.phoneMLDSAPb = mldsaPub
		for _, m := range f.members {
			if m.endpoint != nil {
				_ = m.endpoint.InstallLease(l, nowMs())
			}
		}
		f.recoveryEd = nextRecoveryEd
		f.recoveryPQ = nextRecPQ
		f.recoveryPQPb = nextRecPQPb
		r, err := f.recordFor(candidate.ID)
		if err != nil {
			return response{}, err
		}
		raw, _ := json.Marshal(r)
		return response{Record: raw}, nil
	case "chain":
		l, err := deviceauth.BuildLeasePQ(f.states[len(f.states)-1], f.phoneEd, f.phoneMLDSA, f.states[len(f.states)-1].Core.IssuedAt)
		if err != nil {
			return response{}, err
		}
		lr, _ := l.MarshalBinary()
		r := response{Lease: lr}
		for _, s := range f.states {
			raw, err := s.MarshalBinary()
			if err != nil {
				return response{}, err
			}
			r.States = append(r.States, raw)
		}
		for _, p := range f.proofs {
			if p == nil {
				r.Proofs = append(r.Proofs, nil)
				continue
			}
			raw, err := p.MarshalBinary()
			if err != nil {
				return response{}, err
			}
			r.Proofs = append(r.Proofs, raw)
		}
		return r, nil
	case "record":
		r, err := f.recordFor(q.Member)
		if err != nil {
			return response{}, err
		}
		raw, _ := json.Marshal(r)
		return response{Record: raw}, nil
	case "state":
		sraw, err := f.states[len(f.states)-1].MarshalBinary()
		return response{State: sraw}, err
	case "load":
		if q.Account == "" || len(q.Domain) != 32 || len(q.Genesis) != 32 || len(q.States) == 0 || q.Member == "" || len(q.Seed) != 32 || len(q.X) != 32 || len(q.MLKem) != mlkem.SeedSize {
			return response{}, devicesec.ErrInvalid
		}
		var domain, genesis devicesec.Hash
		copy(domain[:], q.Domain)
		copy(genesis[:], q.Genesis)
		pin := devicesec.Pin{Account: q.Account, Domain: domain, Genesis: genesis}
		states := make([]devicesec.State, 0, len(q.States))
		for _, raw := range q.States {
			st, err := devicesec.ParseState(raw)
			if err != nil {
				return response{}, err
			}
			states = append(states, st)
		}
		proofs := make([]*devicesec.RecoveryStatement, len(states))
		for i := range states {
			if i < len(q.Proofs) && len(q.Proofs[i]) > 0 {
				p, err := devicesec.ParseRecoveryStatement(q.Proofs[i])
				if err != nil {
					return response{}, err
				}
				proofs[i] = &p
			}
		}
		lease, err := devicesec.ParseLease(q.Lease)
		if err != nil {
			return response{}, err
		}
		ed := ed25519.NewKeyFromSeed(q.Seed)
		dk, err := mlkem.NewDecapsulationKey768(q.MLKem)
		if err != nil {
			return response{}, err
		}
		mlkemPub := dk.EncapsulationKey().Bytes()
		ep, err := deviceauth.InitEndpointPQ("", pin, states, proofs, q.Member, q.Seed, q.X, q.MLKem, lease)
		if err != nil {
			return response{}, err
		}
		f.account = q.Account
		f.domain = domain
		f.pin = pin
		f.states = states
		f.proofs = proofs
		if f.mlkemPubs == nil {
			f.mlkemPubs = make(map[string][]byte)
		}
		f.mlkemPubs[q.Member] = mlkemPub
		f.members[q.Member] = &member{ed: ed, x: q.X, mlkemSeed: q.MLKem, mlkemPub: mlkemPub, endpoint: ep}
		return response{}, nil
	case "seal":
		m := f.members[q.Member]
		if m == nil || len(q.Header) == 0 {
			return response{}, errors.New("missing synthetic sender/header")
		}
		h := &pb.Header{}
		if err := proto.Unmarshal(q.Header, h); err != nil {
			return response{}, err
		}
		purpose := devicesec.Purpose(h.Kind)
		kind := uint32(h.Kind)
		if q.Purpose != 0 {
			purpose = devicesec.Purpose(q.Purpose)
			kind = purpose.Kind()
		}
		header := devicesec.Header{Kind: kind, Purpose: purpose, Machine: h.MachineId, Session: h.SessionId, Request: h.RequestId, Seq: h.Seq, Deadline: uint64(h.DeadlineMs), Compression: uint32(h.Compression)}
		wire, err := m.endpoint.Prepare(header, q.SessionSeed, q.Plain)
		if err != nil {
			return response{}, err
		}
		env, err := deviceauth.Envelope(wire)
		if err != nil {
			return response{}, err
		}
		raw, err := proto.Marshal(env)
		return response{Envelope: raw}, err
	case "open":
		m := f.members[q.Member]
		if m == nil {
			return response{}, errors.New("missing synthetic recipient")
		}
		env := &pb.Envelope{}
		if proto.Unmarshal(q.Envelope, env) != nil {
			return response{}, errors.New("bad fixture envelope")
		}
		wire, err := deviceauth.FromEnvelope(env)
		if err != nil {
			return response{}, err
		}
		header, err := devicesec.ParseHeader(wire.Header)
		if err != nil {
			return response{}, err
		}
		live := header.Purpose.Control()
		header, plain, err := m.endpoint.Open(wire, q.SessionSeed, live, nowMs())
		if err != nil {
			return response{}, err
		}
		projection, err := proto.Marshal(deviceauth.Projection(header))
		return response{Header: projection, Plain: plain, Purpose: uint32(header.Purpose)}, err
	}
	return response{}, errors.New("unknown fixture operation")
}

func nowMs() uint64 { return uint64(time.Now().UnixMilli()) }

func main() {
	f := &fixture{members: map[string]*member{}, mlkemPubs: map[string][]byte{}}
	scan := bufio.NewScanner(os.Stdin)
	scan.Buffer(make([]byte, 4096), 16<<20)
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()
	for scan.Scan() {
		var q request
		var result response
		if err := json.Unmarshal(scan.Bytes(), &q); err != nil {
			result.Error = "malformed fixture request"
		} else {
			f.mu.Lock()
			r, e := f.run(q)
			f.mu.Unlock()
			result = r
			if e != nil {
				result.Error = e.Error()
			}
		}
		b, err := json.Marshal(result)
		if err != nil {
			b = []byte(`{"Error":"fixture response encoding failed"}`)
		}
		if _, err = fmt.Fprintln(out, string(b)); err != nil {
			return
		}
		if err = out.Flush(); err != nil {
			return
		}
	}
}
