package linkcore

// FairQueue is bounded by retained payload bytes and entries, with round robin
// peers and flows within each peer. Its owner supplies synchronization.
type FairQueue[T comparable] struct {
	Entries, Bytes, PeerEntries, PeerBytes int
	EmptyPeerException                     bool

	peerMap            map[string]*fairPeer[T]
	peerHead, peerTail *fairPeer[T]
	index              map[T]*fairNode[T]
	extra              map[T][]*fairNode[T]
	count              int
	bytes              int
}

type fairNode[T comparable] struct {
	peer  *fairPeer[T]
	flow  *fairFlow[T]
	bytes int
	value T
	prev  *fairNode[T]
	next  *fairNode[T]
}

type fairFlow[T comparable] struct {
	name  string
	head  *fairNode[T]
	tail  *fairNode[T]
	count int
	prev  *fairFlow[T]
	next  *fairFlow[T]
}

type fairPeer[T comparable] struct {
	name     string
	count    int
	bytes    int
	flows    map[string]*fairFlow[T]
	flowHead *fairFlow[T]
	flowTail *fairFlow[T]
	prev     *fairPeer[T]
	next     *fairPeer[T]
}

func (q *FairQueue[T]) Push(peer, flow string, size int, value T) bool {
	var p *fairPeer[T]
	if q.peerMap != nil {
		p = q.peerMap[peer]
	}
	count, used := 0, 0
	if p != nil {
		count, used = p.count, p.bytes
	}
	if size < 0 || q.count >= q.Entries || size > q.Bytes-q.bytes || count >= q.PeerEntries {
		return false
	}
	if size > q.PeerBytes-used && !(q.EmptyPeerException && count == 0) {
		return false
	}
	if q.peerMap == nil {
		q.peerMap = make(map[string]*fairPeer[T])
		q.index = make(map[T]*fairNode[T])
	}
	if p == nil {
		p = &fairPeer[T]{
			name:  peer,
			flows: make(map[string]*fairFlow[T]),
		}
		q.peerMap[peer] = p
		q.appendPeer(p)
	}
	f := p.flows[flow]
	if f == nil {
		f = &fairFlow[T]{name: flow}
		p.flows[flow] = f
		p.appendFlow(f)
	}
	n := &fairNode[T]{
		peer:  p,
		flow:  f,
		bytes: size,
		value: value,
	}
	f.appendNode(n)
	p.count++
	p.bytes += size
	q.count++
	q.bytes += size
	if _, exists := q.index[value]; !exists {
		q.index[value] = n
	} else {
		if q.extra == nil {
			q.extra = make(map[T][]*fairNode[T])
		}
		q.extra[value] = append(q.extra[value], n)
	}
	return true
}

func (q *FairQueue[T]) Pop(eligible func(T) bool) (T, bool) {
	for p := q.peerHead; p != nil; p = p.next {
		for f := p.flowHead; f != nil; f = f.next {
			for n := f.head; n != nil; n = n.next {
				if !eligible(n.value) {
					continue
				}
				q.movePeerToBack(p)
				p.moveFlowToBack(f)
				val := n.value
				q.removeNode(n)
				return val, true
			}
		}
	}
	var zero T
	return zero, false
}

// PopPriority keeps round robin fairness within the highest eligible priority.
func (q *FairQueue[T]) PopPriority(eligible func(T) bool, priority func(T) uint8) (T, bool) {
	best := uint8(255)
	var bestNode *fairNode[T]
search:
	for p := q.peerHead; p != nil; p = p.next {
		for f := p.flowHead; f != nil; f = f.next {
			for n := f.head; n != nil; n = n.next {
				if !eligible(n.value) {
					continue
				}
				pr := priority(n.value)
				if bestNode == nil || pr < best {
					best = pr
					bestNode = n
					if best == 0 {
						break search
					}
				}
			}
		}
	}
	if bestNode == nil {
		var zero T
		return zero, false
	}
	q.movePeerToBack(bestNode.peer)
	bestNode.peer.moveFlowToBack(bestNode.flow)
	val := bestNode.value
	q.removeNode(bestNode)
	return val, true
}

func (q *FairQueue[T]) Remove(value T) bool {
	if q.index == nil {
		return false
	}
	n := q.index[value]
	if n == nil {
		return false
	}
	q.removeNode(n)
	return true
}

func (q *FairQueue[T]) Len() int       { return q.count }
func (q *FairQueue[T]) UsedBytes() int { return q.bytes }

func (q *FairQueue[T]) appendPeer(p *fairPeer[T]) {
	p.prev = q.peerTail
	p.next = nil
	if q.peerTail != nil {
		q.peerTail.next = p
	} else {
		q.peerHead = p
	}
	q.peerTail = p
}

func (q *FairQueue[T]) unlinkPeer(p *fairPeer[T]) {
	if p.prev != nil {
		p.prev.next = p.next
	} else {
		q.peerHead = p.next
	}
	if p.next != nil {
		p.next.prev = p.prev
	} else {
		q.peerTail = p.prev
	}
	p.prev, p.next = nil, nil
}

func (q *FairQueue[T]) movePeerToBack(p *fairPeer[T]) {
	if q.peerTail == p {
		return
	}
	q.unlinkPeer(p)
	q.appendPeer(p)
}

func (p *fairPeer[T]) appendFlow(f *fairFlow[T]) {
	f.prev = p.flowTail
	f.next = nil
	if p.flowTail != nil {
		p.flowTail.next = f
	} else {
		p.flowHead = f
	}
	p.flowTail = f
}

func (p *fairPeer[T]) unlinkFlow(f *fairFlow[T]) {
	if f.prev != nil {
		f.prev.next = f.next
	} else {
		p.flowHead = f.next
	}
	if f.next != nil {
		f.next.prev = f.prev
	} else {
		p.flowTail = f.prev
	}
	f.prev, f.next = nil, nil
}

func (p *fairPeer[T]) moveFlowToBack(f *fairFlow[T]) {
	if p.flowTail == f {
		return
	}
	p.unlinkFlow(f)
	p.appendFlow(f)
}

func (f *fairFlow[T]) appendNode(n *fairNode[T]) {
	n.prev = f.tail
	n.next = nil
	if f.tail != nil {
		f.tail.next = n
	} else {
		f.head = n
	}
	f.tail = n
	f.count++
}

func (f *fairFlow[T]) unlinkNode(n *fairNode[T]) {
	if n.prev != nil {
		n.prev.next = n.next
	} else {
		f.head = n.next
	}
	if n.next != nil {
		n.next.prev = n.prev
	} else {
		f.tail = n.prev
	}
	n.prev, n.next = nil, nil
	f.count--
}

func (q *FairQueue[T]) removeNode(n *fairNode[T]) {
	p := n.peer
	f := n.flow
	f.unlinkNode(n)
	p.count--
	p.bytes -= n.bytes
	q.count--
	q.bytes -= n.bytes

	if q.index[n.value] == n {
		if dups := q.extra[n.value]; len(dups) > 0 {
			q.index[n.value] = dups[0]
			if len(dups) == 1 {
				delete(q.extra, n.value)
			} else {
				q.extra[n.value] = dups[1:]
			}
		} else {
			delete(q.index, n.value)
		}
	} else if dups := q.extra[n.value]; len(dups) > 0 {
		for i, dn := range dups {
			if dn == n {
				copy(dups[i:], dups[i+1:])
				dups[len(dups)-1] = nil
				dups = dups[:len(dups)-1]
				if len(dups) == 0 {
					delete(q.extra, n.value)
				} else {
					q.extra[n.value] = dups
				}
				break
			}
		}
	}

	if f.count == 0 {
		p.unlinkFlow(f)
		delete(p.flows, f.name)
	}
	if p.count == 0 {
		q.unlinkPeer(p)
		delete(q.peerMap, p.name)
	}
	var zero T
	n.peer, n.flow, n.value = nil, nil, zero
}
