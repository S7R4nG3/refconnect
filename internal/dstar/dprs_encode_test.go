package dstar

// Test-only DPRS encoder: the router sends DPRS block by block
// (DPRSBlocks), but the decoder tests need whole scrambled frame runs.

// nextDataSeq advances seq by one (mod 21). If the new seq lands on a
// sync frame (0), the sync triplet is appended to out and seq advances
// again so the caller always gets a data-frame sequence number.
func nextDataSeq(seq uint8, out *[][3]byte) uint8 {
	seq = (seq + 1) % (MaxSeq + 1)
	if seq == 0 {
		*out = append(*out, SyncSlowData)
		seq = (seq + 1) % (MaxSeq + 1)
	}
	return seq
}

// EncodeDPRSFrames chunks a DPRS sentence into scrambled slow-data triplets,
// one per outgoing D-STAR voice frame. startSeq is the sequence number of
// the first emitted frame; each subsequent frame increments seq (mod 21),
// matching how the voice TX path numbers frames.
//
// Sync frames (seq == 0) are automatically inserted with the D-STAR sync
// pattern so that receivers can locate superframe boundaries.
//
// Returns a slice of [3]byte triplets (already scrambled) ready to drop
// into consecutive DVFrame.SlowData fields.
func EncodeDPRSFrames(sentence string, startSeq uint8) [][3]byte {
	var out [][3]byte
	seq := startSeq

	// If we're starting on a sync frame, emit sync first.
	if seq == 0 {
		out = append(out, SyncSlowData)
		seq = (seq + 1) % (MaxSeq + 1)
	}

	for _, seg := range DPRSBlocks(sentence) {
		// Emit across two consecutive voice frames.
		out = append(out, ScrambleSlowData([3]byte{seg[0], seg[1], seg[2]}, seq))
		seq = nextDataSeq(seq, &out)
		out = append(out, ScrambleSlowData([3]byte{seg[3], seg[4], seg[5]}, seq))
		seq = nextDataSeq(seq, &out)
	}
	return out
}
