#!/usr/bin/env python3
"""Read Wrangler production source metadata and resolve archived PeerVersion web tags."""
import argparse
import json
import re
import subprocess
import sys

SEMVER = re.compile(r'^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$')
PEER_RE = re.compile(r'^const (?:PeerVersion|Version) = (\d+)\s*$', re.M)
RELAY_RE = re.compile(r'^const Version = (\d+)\s*$', re.M)


def source(rows):
    for row in rows:
        status = row.get('Status', '')
        succeeded = status == 'just now' or re.fullmatch(r'\d+ (second|minute|hour|day|week|month|year)s? ago', status)
        if row.get('Environment') == 'Production' and row.get('Branch') == 'main' and succeeded:
            commit = row.get('Source', '')
            if not re.fullmatch(r'[0-9a-f]{7}', commit):
                raise ValueError('Production deployment has no verifiable source commit')
            return commit
    raise ValueError('No successful production/main deployment was found')


def _git_text(repo, *args):
    res = subprocess.run(['git', '-C', str(repo), *args], text=True, capture_output=True)
    return res.stdout if res.returncode == 0 else None


def _protocols_at(repo, rev):
    proto_src = _git_text(repo, 'show', f'{rev}:internal/protocol/protocol.go')
    if not proto_src:
        return None, None
    m_peer = PEER_RE.search(proto_src)
    if not m_peer:
        return None, None
    peer = int(m_peer.group(1))
    relay_src = _git_text(repo, 'show', f'{rev}:internal/relayproto/relayproto.go')
    if relay_src:
        m_relay = RELAY_RE.search(relay_src)
        relay = int(m_relay.group(1)) if m_relay else None
    else:
        relay = peer
    return peer, relay


def find_compat_release(repo, target_commit):
    """Return (prev_peer, tag, commit_sha) for the latest N-1 PeerVersion tag sharing RelayVersion and VITE_BASE."""
    target_peer, target_relay = _protocols_at(repo, target_commit)
    if not target_peer or target_peer <= 1 or not target_relay:
        return None
    merged_out = _git_text(repo, 'tag', '--merged', target_commit)
    if not merged_out:
        return None
    tags = []
    for line in merged_out.splitlines():
        tag = line.strip()
        m = SEMVER.match(tag)
        if m:
            tags.append(((int(m.group(1)), int(m.group(2)), int(m.group(3))), tag))
    tags.sort(reverse=True)
    want_peer = target_peer - 1
    for _, tag in tags:
        peer, relay = _protocols_at(repo, tag)
        if peer is None or relay is None:
            continue
        if peer == target_peer:
            continue
        if peer != want_peer:
            continue
        if relay != target_relay:
            return None
        vite_cfg = _git_text(repo, 'show', f'{tag}:web/vite.config.ts') or ''
        if 'VITE_BASE' not in vite_cfg:
            return None
        sha_out = _git_text(repo, 'rev-parse', '-q', '--verify', f'refs/tags/{tag}^{{commit}}')
        if not sha_out:
            return None
        sha = sha_out.strip()
        if not re.fullmatch(r'[0-9a-f]{40}', sha):
            return None
        return want_peer, tag, sha
    return None


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--source', action='store_true')
    parser.add_argument('--commit')
    parser.add_argument('--compat', nargs=2, metavar=('REPO', 'COMMIT'))
    args = parser.parse_args()
    try:
        if args.compat:
            found = find_compat_release(args.compat[0], args.compat[1])
            if found:
                print(f'{found[0]} {found[1]} {found[2]}')
            return 0
        current = source(json.load(sys.stdin))
        if args.source:
            print(current)
        elif not args.commit or not re.fullmatch(r'[0-9a-f]{40}', args.commit):
            raise ValueError('Expected a full release commit')
        elif not args.commit.startswith(current):
            return 1
        return 0
    except (ValueError, TypeError, KeyError) as error:
        print(f'web deployment: {error}', file=sys.stderr)
        return 1


if __name__ == '__main__':
    sys.exit(main())
