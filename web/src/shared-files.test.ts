import { create } from "@bufbuild/protobuf";
import { IDBFactory } from "fake-indexeddb";
import { afterEach, describe, expect, it, vi } from "vitest";
import { CoreHost } from "./core/host";
import { SecurityStoreV4 } from "./core/security-store-v4";
import { DemoRemote } from "./dev/demo";
import {
  EventSchema as WireEventSchema,
  SessionStatus,
  SharedFileSchema,
  ToolKind,
} from "./gen/remoteagent/v1/event_pb";
import { Agent, ApprovalMode } from "./gen/remoteagent/v1/event_pb";
import { SessionSchema } from "./gen/remoteagent/v1/local_pb";
import { MachineMetaSchema } from "./gen/remoteagent/v1/remote_pb";
import { EventSchema as CoreEventSchema, ScreenTarget, type MediaEvent } from "./gen/remoteagent/core/v1/app_pb";
import { deferred, waitForScreen } from "./test/wait";
import { DemoSecuritySchema, SecurityStorageEffectSchema, SecurityStorageOp, SeedDemoWorldEventSchema } from "./gen/remoteagent/core/v1/security_pb";
import { SharedFileCardStatus, SharedFileFailureKind } from "./gen/remoteagent/core/v1/session_view_pb";
import {
  SharedFileConfigEventSchema,
  SharedFileDeleteLocalEffectSchema,
  SharedFileDeletePartialEffectSchema,
  SharedFileDeleteSessionEffectSchema,
  SharedFileInspectDiskEffectSchema,
  SharedFileIOErrorKind,
  SharedFileScanLocalEffectSchema,
  SharedFileVerifyAndCommitEffectSchema,
  SharedFileWriteChunkEffectSchema,
} from "./gen/remoteagent/core/v1/shared_files_pb";
import { hashBlobStreaming } from "./shared-file-sha256";
import {
  bytesToHex,
  decodeSegment,
  DELIVER_CLEANUP_DELAY_MS,
  MemorySharedFileStore,
  OpfsSharedFileStore,
  parsePartialMeta,
  safeSegment,
  SHARED_FILE_META_VERSION,
  StorageQuotaError,
  type DiskInspectResult,
  type ScannedSharedFileEntry,
  type SharedFileStore,
  type WriteChunkParams,
} from "./shared-file-store";
import { DELIVER_REVOKE_DELAY_MS, saveBlobAsDownload, SharedFileExecutor, WEB_LOCAL_CACHE_MAX_BYTES } from "./shared-files";

async function sha256Of(data: Uint8Array): Promise<Uint8Array> {
  const buf = new ArrayBuffer(data.byteLength);
  new Uint8Array(buf).set(data);
  const digest = await crypto.subtle.digest("SHA-256", buf);
  return new Uint8Array(digest);
}

describe("SharedFileExecutor FIFO queue and platform I/O", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("serializes all 8 storage Effects strictly on one global FIFO queue across keys", async () => {
    const order: string[] = [];
    let active = 0;
    let maxConcurrent = 0;
    const gate = async (label: string, turns: number) => {
      active++;
      maxConcurrent = Math.max(maxConcurrent, active);
      order.push(`start:${label}`);
      for (let i = 0; i < Math.max(1, Math.ceil(turns / 5)); i++) {
        await Promise.resolve();
      }
      order.push(`end:${label}`);
      active--;
    };

    const backing = new MemorySharedFileStore();
    const store: SharedFileStore = {
      async scanLocal(): Promise<ScannedSharedFileEntry[]> {
        await gate("scan", 20);
        return backing.scanLocal();
      },
      async inspectDisk(): Promise<DiskInspectResult> {
        await gate("inspect", 15);
        return backing.inspectDisk();
      },
      async writeChunk(params: WriteChunkParams): Promise<void> {
        await gate(`write:${params.sessionId}/${params.fileId}`, 10);
        return backing.writeChunk(params);
      },
      readPartialBlob: (s, f) => backing.readPartialBlob(s, f),
      async commitPartial(s, f, totalSizeBytes): Promise<Blob> {
        await gate(`commit:${s}/${f}`, 10);
        return backing.commitPartial(s, f, totalSizeBytes);
      },
      getCompletedBlob: (s, f) => backing.getCompletedBlob(s, f),
      async deletePartial(s, f): Promise<void> {
        await gate(`delPartial:${s}/${f}`, 5);
        return backing.deletePartial(s, f);
      },
      async deleteLocal(s, f): Promise<void> {
        await gate(`delLocal:${s}/${f}`, 5);
        return backing.deleteLocal(s, f);
      },
      async dropSession(s): Promise<void> {
        await gate(`delSession:${s}`, 5);
        return backing.dropSession(s);
      },
      async clearAll(): Promise<void> {
        await gate("clearAll", 5);
        return backing.clearAll();
      },
    };

    const events: MediaEvent["event"][] = [];
    const exec = new SharedFileExecutor({ store, onEvent: (ev) => events.push(ev) });
    const data = new Uint8Array([1, 2, 3, 4]);
    const digest = await sha256Of(data);

    exec.handleScanLocal(create(SharedFileScanLocalEffectSchema, { opId: 1n }));
    exec.handleInspectDisk(
      create(SharedFileInspectDiskEffectSchema, { opId: 2n, sessionId: "s1", fileId: "f1", requiredBytes: 4n }),
    );
    exec.handleWriteChunk(
      create(SharedFileWriteChunkEffectSchema, {
        opId: 3n,
        sessionId: "s1",
        fileId: "f1",
        displayName: "a.bin",
        offset: 0n,
        data,
        totalSizeBytes: 4n,
        chunkBytes: 16,
        committedOffset: 4n,
        expectedSha256: digest,
        resetPartial: true,
      }),
    );
    exec.handleVerifyAndCommit(
      create(SharedFileVerifyAndCommitEffectSchema, {
        opId: 4n,
        sessionId: "s1",
        fileId: "f1",
        displayName: "a.bin",
        totalSizeBytes: 4n,
        expectedSha256: digest,
        deliverOnly: false,
      }),
    );
    exec.handleDeletePartial(create(SharedFileDeletePartialEffectSchema, { sessionId: "s2", fileId: "f2" }));
    exec.handleDeleteLocal(create(SharedFileDeleteLocalEffectSchema, { sessionId: "s1", fileId: "f1" }));
    exec.handleDeleteSession(create(SharedFileDeleteSessionEffectSchema, { sessionId: "s2" }));
    exec.handleClearAll();

    await exec.whenIdle();

    expect(maxConcurrent).toBe(1);
    expect(order).toEqual([
      "start:scan",
      "end:scan",
      "start:inspect",
      "end:inspect",
      "start:write:s1/f1",
      "end:write:s1/f1",
      "start:commit:s1/f1",
      "end:commit:s1/f1",
      "start:delPartial:s2/f2",
      "end:delPartial:s2/f2",
      "start:delLocal:s1/f1",
      "end:delLocal:s1/f1",
      "start:delSession:s2",
      "end:delSession:s2",
      "start:clearAll",
      "end:clearAll",
    ]);
    expect(events.map((e) => e.case)).toEqual([
      "sharedFileLocalScanned",
      "sharedFileDiskInspected",
      "sharedFileWriteChunkResult",
      "sharedFileVerifyAndCommitResult",
    ]);
  });

  it("writes v2 metadata, truncates on reset/write, rejects legacy .meta.json, and maps quota errors", async () => {
    const store = new MemorySharedFileStore({ maxBytes: 12 });
    const sha = await sha256Of(new Uint8Array([1, 2, 3, 4]));
    const shaHex = bytesToHex(sha);

    // Reject legacy v1 .meta.json format.
    expect(
      parsePartialMeta(JSON.stringify({ nextOffset: 4, sizeBytes: "8", chunkBytes: 4, sha256Hex: shaHex })),
    ).toBeUndefined();
    expect(decodeSegment(safeSegment("sess/中文-1"))).toBe("sess/中文-1");

    // Seed legacy partial -> scanLocal emits malformed entry (committedOffset = 0) so Core emits DeletePartial.
    store.seedPartialRaw(
      "s-legacy",
      "f-old",
      JSON.stringify({ nextOffset: 4, sizeBytes: "8", chunkBytes: 4, sha256Hex: shaHex }),
      new Uint8Array([9, 9, 9, 9]),
    );
    const scannedLegacy = await store.scanLocal();
    expect(scannedLegacy).toHaveLength(1);
    expect(scannedLegacy[0]).toMatchObject({
      sessionId: "s-legacy",
      fileId: "f-old",
      completed: false,
      committedOffset: 0n,
      expectedSizeBytes: 0n,
    });
    await store.deletePartial("s-legacy", "f-old");

    // Write chunk 0 (8 bytes), then overwrite with resetPartial=true (4 bytes) -> truncated to 4 bytes.
    await store.writeChunk({
      sessionId: "s1",
      fileId: "f1",
      displayName: "demo.bin",
      offset: 0n,
      data: new Uint8Array([1, 2, 3, 4, 5, 6, 7, 8]),
      totalSizeBytes: 8n,
      chunkBytes: 8,
      committedOffset: 8n,
      expectedSha256: sha,
      resetPartial: true,
    });
    await store.writeChunk({
      sessionId: "s1",
      fileId: "f1",
      displayName: "demo.bin",
      offset: 0n,
      data: new Uint8Array([1, 2, 3, 4]),
      totalSizeBytes: 4n,
      chunkBytes: 4,
      committedOffset: 4n,
      expectedSha256: sha,
      resetPartial: true,
    });
    const partial = await store.readPartialBlob("s1", "f1");
    expect(partial?.size).toBe(4);

    // Quota exhaustion on writeChunk maps strictly to SHARED_FILE_IO_ERROR_KIND_STORAGE_FULL.
    const events: MediaEvent["event"][] = [];
    const exec = new SharedFileExecutor({ store, onEvent: (ev) => events.push(ev) });
    exec.handleWriteChunk(
      create(SharedFileWriteChunkEffectSchema, {
        opId: 10n,
        sessionId: "s1",
        fileId: "f-big",
        displayName: "big.bin",
        offset: 0n,
        data: new Uint8Array(20),
        totalSizeBytes: 20n,
        chunkBytes: 20,
        committedOffset: 20n,
        expectedSha256: sha,
        resetPartial: true,
      }),
    );
    await exec.whenIdle();
    const res = events[0];
    expect(res.case).toBe("sharedFileWriteChunkResult");
    if (res.case === "sharedFileWriteChunkResult") {
      expect(res.value.ok).toBe(false);
      expect(res.value.errorKind).toBe(SharedFileIOErrorKind.SHARED_FILE_IO_ERROR_KIND_STORAGE_FULL);
    }

    // Commit quota failure preserves .part for retry.
    const tightStore = new MemorySharedFileStore({ maxBytes: 5 });
    await tightStore.writeChunk({
      sessionId: "s1",
      fileId: "f-tight",
      displayName: "tight.bin",
      offset: 0n,
      data: new Uint8Array([1, 2, 3, 4]),
      totalSizeBytes: 4n,
      chunkBytes: 4,
      committedOffset: 4n,
      expectedSha256: sha,
      resetPartial: true,
    });
    const commitEvents: MediaEvent["event"][] = [];
    const exec2 = new SharedFileExecutor({ store: tightStore, onEvent: (ev) => commitEvents.push(ev) });
    // Simulate a quota error during commitPartial (e.g. fallback copy when OPFS move() is unavailable).
    const commitSpy = vi.spyOn(tightStore, "commitPartial").mockRejectedValueOnce(new StorageQuotaError());
    exec2.handleVerifyAndCommit(
      create(SharedFileVerifyAndCommitEffectSchema, {
        opId: 11n,
        sessionId: "s1",
        fileId: "f-tight",
        displayName: "tight.bin",
        totalSizeBytes: 4n,
        expectedSha256: sha,
        deliverOnly: false,
      }),
    );
    await exec2.whenIdle();
    commitSpy.mockRestore();
    const cres = commitEvents[0];
    expect(cres.case).toBe("sharedFileVerifyAndCommitResult");
    if (cres.case === "sharedFileVerifyAndCommitResult") {
      expect(cres.value.ok).toBe(false);
      expect(cres.value.errorKind).toBe(SharedFileIOErrorKind.SHARED_FILE_IO_ERROR_KIND_STORAGE_FULL);
    }
    expect((await tightStore.readPartialBlob("s1", "f-tight"))?.size).toBe(4);
    // In-place commitPartial without extra quota succeeds within the exact 4-byte cap.
    const okBlob = await tightStore.commitPartial("s1", "f-tight", 4);
    expect(okBlob.size).toBe(4);
  });

  it("handles 0-byte verify, deliver_only direct save without caching, checksum mismatch, and LocalMissing", async () => {
    const store = new MemorySharedFileStore();
    const events: MediaEvent["event"][] = [];
    const delivered: Array<{ name: string; size: number; type: string }> = [];
    const exec = new SharedFileExecutor({
      store,
      onEvent: (ev) => events.push(ev),
      onDeliverOnly: (blob, displayName) => delivered.push({ name: displayName, size: blob.size, type: blob.type }),
    });

    // 0-byte file verification and commit.
    const emptySha = await sha256Of(new Uint8Array(0));
    exec.handleWriteChunk(
      create(SharedFileWriteChunkEffectSchema, {
        opId: 1n,
        sessionId: "s1",
        fileId: "empty",
        displayName: "empty.txt",
        offset: 0n,
        data: new Uint8Array(0),
        totalSizeBytes: 0n,
        chunkBytes: 16,
        committedOffset: 0n,
        expectedSha256: emptySha,
        resetPartial: true,
      }),
    );
    exec.handleVerifyAndCommit(
      create(SharedFileVerifyAndCommitEffectSchema, {
        opId: 2n,
        sessionId: "s1",
        fileId: "empty",
        displayName: "empty.txt",
        totalSizeBytes: 0n,
        expectedSha256: emptySha,
        deliverOnly: false,
      }),
    );
    await exec.whenIdle();
    expect(events[1].case === "sharedFileVerifyAndCommitResult" && events[1].value.ok).toBe(true);
    expect((await store.getCompletedBlob("s1", "empty"))?.size).toBe(0);

    // deliver_only verifies, delivers as application/octet-stream, deletes .part, and does not cache .bin.
    const payload = new Uint8Array([10, 20, 30, 40, 50]);
    const payloadSha = await sha256Of(payload);
    exec.handleWriteChunk(
      create(SharedFileWriteChunkEffectSchema, {
        opId: 3n,
        sessionId: "s1",
        fileId: "big",
        displayName: "archive.tar",
        offset: 0n,
        data: payload,
        totalSizeBytes: 5n,
        chunkBytes: 16,
        committedOffset: 5n,
        expectedSha256: payloadSha,
        resetPartial: true,
      }),
    );
    exec.handleVerifyAndCommit(
      create(SharedFileVerifyAndCommitEffectSchema, {
        opId: 4n,
        sessionId: "s1",
        fileId: "big",
        displayName: "archive.tar",
        totalSizeBytes: 5n,
        expectedSha256: payloadSha,
        deliverOnly: true,
      }),
    );
    await exec.whenIdle();
    expect(delivered).toEqual([{ name: "archive.tar", size: 5, type: "application/octet-stream" }]);
    expect(await store.getCompletedBlob("s1", "big")).toBeUndefined();
    expect(await store.readPartialBlob("s1", "big")).toBeUndefined();

    // Checksum mismatch deletes .part and reports CHECKSUM_MISMATCH.
    const badSha = new Uint8Array(32).fill(0xff);
    exec.handleWriteChunk(
      create(SharedFileWriteChunkEffectSchema, {
        opId: 5n,
        sessionId: "s1",
        fileId: "bad",
        displayName: "bad.bin",
        offset: 0n,
        data: payload,
        totalSizeBytes: 5n,
        chunkBytes: 16,
        committedOffset: 5n,
        expectedSha256: badSha,
        resetPartial: true,
      }),
    );
    exec.handleVerifyAndCommit(
      create(SharedFileVerifyAndCommitEffectSchema, {
        opId: 6n,
        sessionId: "s1",
        fileId: "bad",
        displayName: "bad.bin",
        totalSizeBytes: 5n,
        expectedSha256: badSha,
        deliverOnly: false,
      }),
    );
    await exec.whenIdle();
    const badRes = events.at(-1)!;
    expect(badRes.case).toBe("sharedFileVerifyAndCommitResult");
    if (badRes.case === "sharedFileVerifyAndCommitResult") {
      expect(badRes.value.ok).toBe(false);
      expect(badRes.value.errorKind).toBe(SharedFileIOErrorKind.SHARED_FILE_IO_ERROR_KIND_CHECKSUM_MISMATCH);
    }
    expect(await store.readPartialBlob("s1", "bad")).toBeUndefined();

    // Missing completed copy triggers SharedFileLocalMissingEvent.
    const missing = await exec.ensureBlob("s1", "evicted", { reportMissing: true });
    expect(missing).toBeUndefined();
    const missEv = events.at(-1)!;
    expect(missEv.case).toBe("sharedFileLocalMissing");
    if (missEv.case === "sharedFileLocalMissing") {
      expect(missEv.value).toMatchObject({ sessionId: "s1", fileId: "evicted" });
    }
  });

  it("OpfsSharedFileStore falls back cleanly to memory when OPFS is unavailable and uses storage.estimate()", async () => {
    vi.stubGlobal("navigator", {
      storage: {
        estimate: async () => ({ quota: 200_000_000, usage: 50_000_000 }),
        getDirectory: async () => {
          throw new DOMException("denied", "SecurityError");
        },
      },
    });
    const store = new OpfsSharedFileStore();
    expect(await store.inspectDisk()).toEqual({ known: true, availableBytes: 150_000_000n });

    // Writing falls back cleanly to in-memory storage when getDirectory() throws.
    const sha = await sha256Of(new Uint8Array([7, 8, 9]));
    await store.writeChunk({
      sessionId: "s-fb",
      fileId: "f-fb",
      displayName: "fb.bin",
      offset: 0n,
      data: new Uint8Array([7, 8, 9]),
      totalSizeBytes: 3n,
      chunkBytes: 16,
      committedOffset: 3n,
      expectedSha256: sha,
      resetPartial: true,
    });
    expect(await store.scanLocal()).toHaveLength(1);
    const committed = await store.commitPartial("s-fb", "f-fb", 3);
    expect(committed.size).toBe(3);
    expect((await store.getCompletedBlob("s-fb", "f-fb"))?.size).toBe(3);
    // Once OPFS is disabled, inspectDisk falls back cleanly to known=false.
    expect(await store.inspectDisk()).toEqual({ known: false, availableBytes: 0n });
    expect(new StorageQuotaError().name).toBe("StorageQuotaError");
  });

  it("hashBlobStreaming matches WebCrypto SHA-256 across block boundaries and multi-slice blobs", async () => {
    for (const size of [0, 1, 55, 56, 63, 64, 65, 128, 10_000]) {
      const data = new Uint8Array(size);
      for (let i = 0; i < size; i++) data[i] = (i * 31 + 7) & 0xff;
      const expected = new Uint8Array(await crypto.subtle.digest("SHA-256", data));
      const got = await hashBlobStreaming(new Blob([data]), size, 137);
      expect(bytesToHex(got)).toBe(bytesToHex(expected));
    }
  });

  it("emits WriteChunk/VerifyAndCommit/ScanLocal results only once even if onEvent throws, and reports non-empty scan error on quota failure", async () => {
    const store = new MemorySharedFileStore();
    const payload = new Uint8Array([1, 2, 3, 4]);
    const hash = new Uint8Array(await crypto.subtle.digest("SHA-256", payload));
    const events: MediaEvent["event"][] = [];
    const exec = new SharedFileExecutor({
      store,
      onEvent: (ev) => {
        events.push(ev);
        throw new Error("boom in listener");
      },
    });

    exec.handleWriteChunk(
      create(SharedFileWriteChunkEffectSchema, {
        opId: 101n,
        sessionId: "s1",
        fileId: "f1",
        displayName: "a.bin",
        offset: 0n,
        data: payload,
        totalSizeBytes: 4n,
        chunkBytes: 4,
        committedOffset: 4n,
        expectedSha256: hash,
        resetPartial: true,
      }),
    );
    exec.handleVerifyAndCommit(
      create(SharedFileVerifyAndCommitEffectSchema, {
        opId: 102n,
        sessionId: "s1",
        fileId: "f1",
        displayName: "a.bin",
        totalSizeBytes: 4n,
        expectedSha256: hash,
        deliverOnly: false,
      }),
    );
    await exec.whenIdle();

    expect(events).toHaveLength(2);
    expect(events[0].case === "sharedFileWriteChunkResult" && events[0].value.ok && events[0].value.opId === 101n).toBe(true);
    expect(events[1].case === "sharedFileVerifyAndCommitResult" && events[1].value.ok && events[1].value.opId === 102n).toBe(true);

    // Quota failure during scanLocal must produce a non-empty error so Core never treats it as empty disk.
    const scanEvents: MediaEvent["event"][] = [];
    const scanSpy = vi.spyOn(store, "scanLocal").mockRejectedValueOnce(new StorageQuotaError());
    const exec2 = new SharedFileExecutor({ store, onEvent: (ev) => scanEvents.push(ev) });
    exec2.handleScanLocal(create(SharedFileScanLocalEffectSchema, { opId: 103n }));
    await exec2.whenIdle();
    scanSpy.mockRestore();

    expect(scanEvents).toHaveLength(1);
    expect(scanEvents[0].case).toBe("sharedFileLocalScanned");
    if (scanEvents[0].case === "sharedFileLocalScanned") {
      expect(scanEvents[0].value.opId).toBe(103n);
      expect(scanEvents[0].value.error.length).toBeGreaterThan(0);
    }
  });
});

describe("CoreHost real Core WASM shared-file smoke test", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("runs scan, chunked download, pause/resume, auto-open, and > localCacheMaxBytes deliver_only through real Core", async () => {
    // Lock down the production 50 MiB web cap, then override Core's cap to 2 MiB for this test so
    // `largeBytes` (2 MiB + 1 B) still spans 3 x 768 KiB download chunks and 3 x 1 MiB streaming
    // SHA-256 slices across the exact > localCacheMaxBytes boundary without hashing 50 MiB in JS.
    expect(WEB_LOCAL_CACHE_MAX_BYTES).toBe(52_428_800n);
    const chunkBytes = 786_432;
    const testLocalCacheMaxBytes = 2n * 1024n * 1024n;
    const smallBytes = new Uint8Array(chunkBytes + 1024);
    for (let i = 0; i < smallBytes.length; i++) smallBytes[i] = i % 251;
    const smallSha = await sha256Of(smallBytes);

    const largeSize = Number(testLocalCacheMaxBytes) + 1;
    const largeBytes = new Uint8Array(largeSize);
    for (let i = 0; i < largeSize; i++) largeBytes[i] = i % 251;
    const largeSha = await sha256Of(largeBytes);

    const demo = DemoRemote.create(new URLSearchParams(), async () => {});
    const mac = (demo as unknown as { demoMachines: Map<string, { meta?: { capabilities?: { sharedFiles?: boolean; blobChunkBytes?: number } } }> }).demoMachines.get("mac")!;
    mac.meta ??= create(MachineMetaSchema, { hostname: "MacBook", capabilities: {} });
    mac.meta.capabilities ??= create(MachineMetaSchema, { capabilities: {} }).capabilities!;
    mac.meta.capabilities.sharedFiles = true;
    mac.meta.capabilities.blobChunkBytes = chunkBytes;

    const demoSessions = (demo as unknown as { demoSessions: Map<string, unknown>; evs: Map<string, unknown[]> });
    demoSessions.demoSessions.set("s-smoke", {
      id: "s-smoke",
      machineId: "mac",
      info: create(SessionSchema, {
        id: "s-smoke",
        title: "smoke",
        cwd: "/tmp",
        agent: Agent.CLAUDE,
        status: SessionStatus.IDLE,
        mode: ApprovalMode.ASK,
      }),
      metaRev: 1n,
      lastSeq: 1n,
      updatedMs: BigInt(Date.now()),
      endedMs: 0n,
    });
    demoSessions.evs.set("s-smoke", [
      create(WireEventSchema, {
        seq: 1n,
        sessionId: "s-smoke",
        kind: {
          case: "toolCall",
          value: {
            callId: "c1",
            kind: ToolKind.OTHER,
            title: "send_file",
            status: "completed",
            exitCode: 0,
            sharedFiles: [
              create(SharedFileSchema, { fileId: "f-small", name: "small.bin", sizeBytes: BigInt(smallBytes.length), sha256: smallSha, path: "/tmp/small.bin" }),
              create(SharedFileSchema, { fileId: "f-large", name: "large.bin", sizeBytes: BigInt(largeSize), sha256: largeSha, path: "/tmp/large.bin" }),
              create(SharedFileSchema, { fileId: "f-resumed", name: "resumed.bin", sizeBytes: BigInt(smallBytes.length), sha256: smallSha, path: "/tmp/resumed.bin" }),
            ],
          },
        },
      }),
    ]);

    // Seed a valid v2 partial + a legacy corrupt partial before startup scan.
    demo.sharedFileStore.seedPartialRaw(
      "s-smoke",
      "f-resumed",
      JSON.stringify({
        v: SHARED_FILE_META_VERSION,
        sessionId: "s-smoke",
        fileId: "f-resumed",
        displayName: "resumed.bin",
        totalSizeBytes: String(smallBytes.length),
        chunkBytes,
        committedOffset: String(chunkBytes),
        expectedSha256: bytesToHex(smallSha),
      }),
      smallBytes.subarray(0, chunkBytes),
    );
    demo.sharedFileStore.seedPartialRaw(
      "s-smoke",
      "f-legacy",
      JSON.stringify({ nextOffset: 10, sizeBytes: "20", chunkBytes: 10, sha256Hex: bytesToHex(smallSha) }),
      new Uint8Array(10),
    );

    const fetchedOffsets: Array<{ fileId: string; offset: bigint }> = [];
    vi.spyOn(demo, "readBlobChunk").mockImplementation(async (_sid, fileId, offset) => {
      fetchedOffsets.push({ fileId, offset });
      const src = fileId === "f-large" ? largeBytes : smallBytes;
      const block = new Uint8Array(chunkBytes);
      const off = Number(offset);
      const slice = src.subarray(off, Math.min(src.length, off + chunkBytes));
      block.set(slice, 0);
      return { data: block, totalBytes: BigInt(src.length) };
    });

    const delivered: Array<{ name: string; size: number }> = [];
    const opened: Array<{ sid: string; fileId: string; size: number }> = [];
    const host = new CoreHost(demo, {
      sharedFileStore: demo.sharedFileStore,
      onDeliverLargeSharedFile: (blob, displayName) => delivered.push({ name: displayName, size: blob.size }),
    });
    host.sharedFiles.setAutoOpenHandler((eff, blob) => opened.push({ sid: eff.sessionId, fileId: eff.fileId, size: blob.size }));
    try {
      const demoInternals = demo as unknown as {
        demoMachines: Map<string, import("./test/remote-fixture").TestMachineView>;
        demoSessions: Map<string, import("./test/remote-fixture").TestSessionView>;
        evs: Map<string, import("./gen/remoteagent/v1/event_pb").Event[]>;
        demoSessionProto: (s: import("./test/remote-fixture").TestSessionView) => import("./gen/remoteagent/core/v1/security_pb").DemoSession;
        demoSessionEventsProto: (sid: string, list: import("./gen/remoteagent/v1/event_pb").Event[], replace?: boolean) => import("./gen/remoteagent/core/v1/security_pb").DemoSessionEvents;
      };
      const { DemoMachineSchema } = await import("./gen/remoteagent/core/v1/security_pb");
      const { MachineMetaSchema } = await import("./gen/remoteagent/v1/remote_pb");
      const { toBinary } = await import("@bufbuild/protobuf");
      host.dispatch(
        create(CoreEventSchema, {
          domain: { case: "security", value: { event: {
            case: "seedDemoWorld",
            value: create(SeedDemoWorldEventSchema, {
              clearDirectReports: true,
              machines: [...demoInternals.demoMachines.values()].map((m) =>
                create(DemoMachineSchema, {
                  machineId: m.id,
                  online: m.online,
                  lastSeenMs: m.lastSeenMs,
                  rawMeta: m.meta ? toBinary(MachineMetaSchema, m.meta) : new Uint8Array(),
                }),
              ),
              sessions: [...demoInternals.demoSessions.values()].map((s) => demoInternals.demoSessionProto(s)),
              sessionEvents: [...demoInternals.evs.entries()].map(([sid, list]) =>
                demoInternals.demoSessionEventsProto(sid, list, true),
              ),
              security: create(DemoSecuritySchema, {
                isMember: true,
                selfDeviceId: "me",
                authorityDeviceId: "me",
                trustedMachineIds: ["mac"],
                trustedClientIds: ["me"],
                headEpoch: 1n,
              }),
            }),
          } } },
        }),
      );
      host.start();
      host.dispatchMedia({
        case: "sharedFileConfig",
        value: create(SharedFileConfigEventSchema, {
          localCacheMaxBytes: testLocalCacheMaxBytes,
          storageFullKind: SharedFileFailureKind.BROWSER_STORAGE_FULL,
          scanLocal: false,
        }),
      });
      host.watchSession("s-smoke");
      host.sessionOpen("s-smoke", false);
      const leaveVisible = host.enterVisibleSession("s-smoke");

      const getCard = (fid: string) => {
        const vm = host.viewSession("s-smoke");
        for (const it of vm.timeline?.items ?? []) {
          if (it.kind.case === "sharedFiles") {
            const f = it.kind.value.files.find((x) => x.fileId === fid);
            if (f) return f;
          }
        }
        return undefined;
      };

      // Startup scan restores f-resumed as PAUSED and deletes legacy f-legacy.
      await waitForScreen(host, ScreenTarget.SESSION, () => getCard("f-resumed")?.status === SharedFileCardStatus.PAUSED);
      await host.sharedFiles.whenIdle();
      expect(await demo.sharedFileStore.readPartialBlob("s-smoke", "f-legacy")).toBeUndefined();

      // Resume f-resumed: should only fetch offset=chunkBytes, verify, commit, and auto-open.
      host.sharedFileStartDownload("s-smoke", "f-resumed", true);
      await waitForScreen(host, ScreenTarget.SESSION, () => getCard("f-resumed")?.status === SharedFileCardStatus.DOWNLOADED);
      expect(fetchedOffsets).toEqual([{ fileId: "f-resumed", offset: BigInt(chunkBytes) }]);
      expect(opened).toEqual([{ sid: "s-smoke", fileId: "f-resumed", size: smallBytes.length }]);

      // Leaving session revokes auto-open for f-small.
      leaveVisible();
      host.sharedFileStartDownload("s-smoke", "f-small", true);
      await waitForScreen(host, ScreenTarget.SESSION, () => getCard("f-small")?.status === SharedFileCardStatus.DOWNLOADED);
      expect(opened).toHaveLength(1);

      // > localCacheMaxBytes file (2 MiB + 1 B across 3 chunks and 3 streaming SHA-256 slices):
      // Core sets deliver_only = true -> triggers browser save, returns to AVAILABLE, not cached.
      host.enterVisibleSession("s-smoke");
      host.sharedFileStartDownload("s-smoke", "f-large", true);
      await waitForScreen(host, ScreenTarget.SESSION, () =>
        delivered.length === 1 && getCard("f-large")?.status === SharedFileCardStatus.AVAILABLE,
      );
      expect(fetchedOffsets.filter((x) => x.fileId === "f-large").map((x) => x.offset)).toEqual([
        0n,
        BigInt(chunkBytes),
        BigInt(chunkBytes * 2),
      ]);
      expect(delivered).toEqual([{ name: "large.bin", size: largeSize }]);
      expect(await demo.sharedFileStore.getCompletedBlob("s-smoke", "f-large")).toBeUndefined();
      expect(await demo.sharedFileStore.readPartialBlob("s-smoke", "f-large")).toBeUndefined();
      expect(opened).toHaveLength(1);
    } finally {
      host.dispose();
      demo.dispose();
    }
  });

  it("routes logout ClearAccountCachesEffect through active CoreHost FIFO queue once (not CLEAR_ALL) and waits for in-flight writes before resolving", async () => {
    const baseStore = new MemorySharedFileStore();
    const order: string[] = [];
    let releaseWrite!: () => void;
    const writeGate = new Promise<void>((res) => { releaseWrite = res; });
    let clearAllCount = 0;

    const origWrite = baseStore.writeChunk.bind(baseStore);
    const origClear = baseStore.clearAll.bind(baseStore);
    const writeStarted = deferred<void>();
    vi.spyOn(baseStore, "writeChunk").mockImplementation(async (params) => {
      order.push("write:start");
      writeStarted.resolve();
      await writeGate;
      await origWrite(params);
      order.push("write:done");
    });
    vi.spyOn(baseStore, "clearAll").mockImplementation(async () => {
      clearAllCount++;
      order.push("clearAll");
      await origClear();
    });

    const host = new CoreHost(undefined, { sharedFileStore: baseStore });
    try {
      const storage = (host as unknown as {
        storage: { handleSecurityEffect(eff: unknown): boolean };
      }).storage;
      const clearedOps: bigint[] = [];
      const cleared55 = deferred<void>();
      const origDispatchSec = (host as unknown as { dispatchSecurity(ev: { case?: string; value?: unknown }): void }).dispatchSecurity.bind(host);
      vi.spyOn(host as unknown as { dispatchSecurity(ev: { case?: string; value?: unknown }): void }, "dispatchSecurity").mockImplementation((ev) => {
        if (ev.case === "accountCachesCleared" && ev.value) {
          const opId = (ev.value as { opId: bigint }).opId;
          clearedOps.push(opId);
          if (opId === 55n) cleared55.resolve();
        }
        origDispatchSec(ev);
      });

      const payload = new Uint8Array([1, 2, 3, 4]);
      const hash = new Uint8Array(await crypto.subtle.digest("SHA-256", payload));
      // Enqueue a slow WriteChunk onto the host's FIFO queue.
      host.sharedFiles.handleWriteChunk(
        create(SharedFileWriteChunkEffectSchema, {
          opId: 1n,
          sessionId: "s-out",
          fileId: "f-out",
          displayName: "out.bin",
          offset: 0n,
          data: payload,
          totalSizeBytes: BigInt(payload.length),
          chunkBytes: 4,
          committedOffset: BigInt(payload.length),
          expectedSha256: hash,
          resetPartial: true,
        }),
      );
      await writeStarted.promise;
      expect(order).toEqual(["write:start"]);

      // Step 1: CLEAR_ALL clears security storage only and must NOT clear shared files.
      const secStore = new SecurityStoreV4(() => new IDBFactory());
      await secStore.executeStorage(create(SecurityStorageEffectSchema, { opId: 0n, op: SecurityStorageOp.CLEAR_ALL }));
      expect(clearAllCount).toBe(0);

      // Step 2: ClearAccountCachesEffect must wait for the in-flight WriteChunk, then run ClearAll ONCE.
      storage.handleSecurityEffect({
        effect: { case: "clearAccountCaches", value: { opId: 55n, preserveServer: "" } },
      });
      await Promise.resolve();
      await Promise.resolve();
      expect(clearedOps).toEqual([]);

      releaseWrite();
      await cleared55.promise;
      expect(clearedOps).toEqual([55n]);

      expect(clearAllCount).toBe(1);
      expect(order).toEqual(["write:start", "write:done", "clearAll"]);
      expect(await baseStore.scanLocal()).toEqual([]);
    } finally {
      host.dispose();
    }
  });

  it("moves OPFS .part to .delivering on deliverOnly so browser reads succeed and cleans up after grace window or reload", async () => {
    vi.useFakeTimers();
    try {
      // Minimal in-memory OPFS directory mock where File snapshots read live from the underlying OPFS entry.
      type DirMap = Map<string, Uint8Array | DirMap>;
      const rootMap: DirMap = new Map();
      const makeDir = (name: string, map: DirMap): FileSystemDirectoryHandle => {
        const makeFileHandle = (fname: string): FileSystemFileHandle => ({
          kind: "file",
          name: fname,
          async createWritable(opts?: { keepExistingData?: boolean }) {
            let buf = opts?.keepExistingData && map.get(fname) instanceof Uint8Array
              ? new Uint8Array(map.get(fname) as Uint8Array)
              : new Uint8Array(0);
            return {
              async write(chunk: unknown) {
                if (typeof chunk === "string") {
                  buf = new TextEncoder().encode(chunk);
                  return;
                }
                if (chunk instanceof Uint8Array) {
                  buf = chunk.slice();
                  return;
                }
                const rec = chunk as { type: string; position?: number; data: Uint8Array };
                const pos = rec.position ?? 0;
                const end = pos + rec.data.byteLength;
                const next = new Uint8Array(Math.max(buf.byteLength, end));
                next.set(buf);
                next.set(rec.data, pos);
                buf = next;
              },
              async truncate(size: number) {
                const next = new Uint8Array(size);
                next.set(buf.subarray(0, size));
                buf = next;
              },
              async close() {
                map.set(fname, buf);
              },
              async abort() {},
            };
          },
          async getFile() {
            const existing = map.get(fname);
            if (!(existing instanceof Uint8Array)) {
              const err = new Error("missing");
              err.name = "NotFoundError";
              throw err;
            }
            // Simulate Chromium OPFS File handle: reading fails if the backing entry was deleted.
            return {
              get size() {
                const cur = map.get(fname);
                return cur instanceof Uint8Array ? cur.byteLength : 0;
              },
              type: "",
              async arrayBuffer() {
                const cur = map.get(fname);
                if (!(cur instanceof Uint8Array)) throw new Error("ERR_FILE_NOT_FOUND");
                return cur.slice().buffer;
              },
              slice(start?: number, end?: number) {
                return {
                  get size() {
                    const cur = map.get(fname);
                    if (!(cur instanceof Uint8Array)) return 0;
                    return cur.subarray(start ?? 0, end ?? cur.byteLength).byteLength;
                  },
                  async arrayBuffer() {
                    const cur = map.get(fname);
                    if (!(cur instanceof Uint8Array)) throw new Error("ERR_FILE_NOT_FOUND");
                    return cur.slice(start ?? 0, end ?? cur.byteLength).buffer;
                  },
                };
              },
            } as unknown as File;
          },
          async move(newName: string) {
            const cur = map.get(fname);
            if (!(cur instanceof Uint8Array)) throw new Error("missing");
            map.delete(fname);
            map.set(newName, cur);
          },
        } as unknown as FileSystemFileHandle);

        return {
          kind: "directory",
          name,
          async getDirectoryHandle(sub: string, opts?: { create?: boolean }) {
            let next = map.get(sub);
            if (!next) {
              if (!opts?.create) {
                const err = new Error("missing");
                err.name = "NotFoundError";
                throw err;
              }
              next = new Map();
              map.set(sub, next);
            }
            return makeDir(sub, next as DirMap);
          },
          async getFileHandle(fname: string, opts?: { create?: boolean }) {
            if (!map.has(fname)) {
              if (!opts?.create) {
                const err = new Error("missing");
                err.name = "NotFoundError";
                throw err;
              }
              map.set(fname, new Uint8Array());
            }
            return makeFileHandle(fname);
          },
          async removeEntry(entryName: string) {
            map.delete(entryName);
          },
          async *entries() {
            for (const [k, v] of map.entries()) {
              yield [k, v instanceof Uint8Array ? makeFileHandle(k) : makeDir(k, v)];
            }
          },
        } as unknown as FileSystemDirectoryHandle;
      };

      vi.stubGlobal("navigator", {
        storage: { getDirectory: async () => makeDir("", rootMap) },
      });

      const store = new OpfsSharedFileStore();
      const events: MediaEvent["event"][] = [];
      let deliveredBlob: Blob | undefined;
      const exec = new SharedFileExecutor({
        store,
        onEvent: (ev) => events.push(ev),
        onDeliverOnly: (blob) => { deliveredBlob = blob; },
      });

      const payload = new Uint8Array([10, 20, 30, 40, 50, 60]);
      const digest = await sha256Of(payload);
      exec.handleWriteChunk(
        create(SharedFileWriteChunkEffectSchema, {
          opId: 1n,
          sessionId: "s-big",
          fileId: "f-big",
          displayName: "movie.bin",
          offset: 0n,
          data: payload,
          totalSizeBytes: BigInt(payload.byteLength),
          chunkBytes: 16,
          committedOffset: BigInt(payload.byteLength),
          expectedSha256: digest,
          resetPartial: true,
        }),
      );
      exec.handleVerifyAndCommit(
        create(SharedFileVerifyAndCommitEffectSchema, {
          opId: 2n,
          sessionId: "s-big",
          fileId: "f-big",
          displayName: "movie.bin",
          totalSizeBytes: BigInt(payload.byteLength),
          expectedSha256: digest,
          deliverOnly: true,
        }),
      );
      await exec.whenIdle();

      expect(deliveredBlob).toBeDefined();
      // .part and .meta.json are gone, .delivering holds the file for the browser's async download read.
      expect(await store.readPartialBlob("s-big", "f-big")).toBeUndefined();
      const sessionDir = (rootMap.get("remote-agent-shared-files") as DirMap).get(safeSegment("s-big")) as DirMap;
      const namesAfterDeliver = [...sessionDir.keys()];
      expect(namesAfterDeliver.some((n) => n.endsWith(".delivering"))).toBe(true);
      expect(namesAfterDeliver.some((n) => n.endsWith(".part") || n.endsWith(".meta.json"))).toBe(false);

      // Browser reads the blob asynchronously AFTER handleVerifyAndCommit returns -> must succeed!
      expect(new Uint8Array(await deliveredBlob!.arrayBuffer())).toEqual(payload);
      // Active .delivering is ignored by scanLocal() and NOT prematurely deleted.
      expect(await store.scanLocal()).toEqual([]);
      expect([...sessionDir.keys()].some((n) => n.endsWith(".delivering"))).toBe(true);

      // After grace period expires, deferred cleanup deletes .delivering.
      await vi.advanceTimersByTimeAsync(DELIVER_CLEANUP_DELAY_MS);
      expect([...sessionDir.keys()]).toEqual([]);

      // Simulate orphaned .delivering left over from a previous tab crash/reload -> pruned by fresh store's scanLocal().
      sessionDir.set(`${safeSegment("f-stale")}.1.delivering`, payload);
      const freshStore = new OpfsSharedFileStore();
      expect(await freshStore.scanLocal()).toEqual([]);
      expect(sessionDir.has(`${safeSegment("f-stale")}.1.delivering`)).toBe(false);
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps saveBlobAsDownload ObjectURL alive for 60s before revoking", async () => {
    vi.useFakeTimers();
    const createUrl = vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:large-file");
    const revokeUrl = vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => undefined);
    const click = vi.fn();
    const remove = vi.fn();
    const appendChild = vi.fn();
    vi.stubGlobal("document", {
      createElement: () => ({ href: "", download: "", style: {}, click, remove }),
      body: { appendChild },
    });
    try {
      saveBlobAsDownload(new Blob([new Uint8Array([1, 2, 3])], { type: "application/octet-stream" }), "large.bin");
      expect(createUrl).toHaveBeenCalledTimes(1);
      expect(click).toHaveBeenCalledTimes(1);
      await vi.advanceTimersByTimeAsync(10_000);
      expect(revokeUrl).not.toHaveBeenCalled();
      await vi.advanceTimersByTimeAsync(DELIVER_REVOKE_DELAY_MS - 10_000);
      expect(revokeUrl).toHaveBeenCalledWith("blob:large-file");
    } finally {
      vi.useRealTimers();
    }
  });

  it("removes 0-byte .bin on copy error when OPFS move() is unavailable so scanLocal stays partial", async () => {
    type DirMap = Map<string, Uint8Array | DirMap>;
    const rootMap: DirMap = new Map();
    const makeDir = (name: string, map: DirMap): FileSystemDirectoryHandle => {
      const makeFileHandle = (fname: string): FileSystemFileHandle => ({
        kind: "file",
        name: fname,
        // Intentionally omit move() to exercise the non-move() stream-copy fallback path.
        async createWritable(opts?: { keepExistingData?: boolean }) {
          let buf = opts?.keepExistingData && map.get(fname) instanceof Uint8Array
            ? new Uint8Array(map.get(fname) as Uint8Array)
            : new Uint8Array(0);
          return {
            async write(chunk: unknown) {
              if (fname.endsWith(".bin")) {
                const err = new Error("disk full");
                err.name = "QuotaExceededError";
                throw err;
              }
              if (typeof chunk === "string") {
                buf = new TextEncoder().encode(chunk);
                return;
              }
              if (chunk instanceof Uint8Array) {
                buf = chunk.slice();
                return;
              }
              const rec = chunk as { type: string; position?: number; data: Uint8Array };
              const pos = rec.position ?? 0;
              const end = pos + rec.data.byteLength;
              const next = new Uint8Array(Math.max(buf.byteLength, end));
              next.set(buf);
              next.set(rec.data, pos);
              buf = next;
            },
            async truncate(size: number) {
              const next = new Uint8Array(size);
              next.set(buf.subarray(0, size));
              buf = next;
            },
            async close() { map.set(fname, buf); },
            async abort() {},
          };
        },
        async getFile() {
          const cur = map.get(fname);
          if (!(cur instanceof Uint8Array)) {
            const err = new Error("missing");
            err.name = "NotFoundError";
            throw err;
          }
          return new File([new Uint8Array(cur)], fname);
        },
      } as unknown as FileSystemFileHandle);

      return {
        kind: "directory",
        name,
        async getDirectoryHandle(sub: string, opts?: { create?: boolean }) {
          let next = map.get(sub);
          if (!next) {
            if (!opts?.create) {
              const err = new Error("missing");
              err.name = "NotFoundError";
              throw err;
            }
            next = new Map();
            map.set(sub, next);
          }
          return makeDir(sub, next as DirMap);
        },
        async getFileHandle(fname: string, opts?: { create?: boolean }) {
          if (!map.has(fname)) {
            if (!opts?.create) {
              const err = new Error("missing");
              err.name = "NotFoundError";
              throw err;
            }
            map.set(fname, new Uint8Array());
          }
          return makeFileHandle(fname);
        },
        async removeEntry(entryName: string) { map.delete(entryName); },
        async *entries() {
          for (const [k, v] of map.entries()) {
            yield [k, v instanceof Uint8Array ? makeFileHandle(k) : makeDir(k, v)];
          }
        },
      } as unknown as FileSystemDirectoryHandle;
    };

    vi.stubGlobal("navigator", {
      storage: { getDirectory: async () => makeDir("", rootMap) },
    });

    const store = new OpfsSharedFileStore();
    const payload = new Uint8Array([1, 2, 3, 4]);
    const digest = await sha256Of(payload);
    await store.writeChunk({
      sessionId: "s-copy",
      fileId: "f-copy",
      displayName: "copy.bin",
      offset: 0n,
      data: payload,
      totalSizeBytes: 4n,
      chunkBytes: 16,
      committedOffset: 4n,
      expectedSha256: digest,
      resetPartial: true,
    });

    await expect(store.commitPartial("s-copy", "f-copy", 4)).rejects.toThrow(StorageQuotaError);

    const sessionDir = (rootMap.get("remote-agent-shared-files") as DirMap).get(safeSegment("s-copy")) as DirMap;
    expect(sessionDir.has(`${safeSegment("f-copy")}.bin`)).toBe(false);
    expect(sessionDir.has(`${safeSegment("f-copy")}.part`)).toBe(true);
    expect(sessionDir.has(`${safeSegment("f-copy")}.meta.json`)).toBe(true);
    const scanned = await store.scanLocal();
    expect(scanned).toHaveLength(1);
    expect(scanned[0].completed).toBe(false);
  });

  it("bounds SharedFileExecutor blobCache by entry count and total bytes with LRU eviction and on-demand store re-read", async () => {
    const store = new MemorySharedFileStore();
    store.seedCompleted("s1", "f1", new Blob([new Uint8Array(6)]));
    store.seedCompleted("s1", "f2", new Blob([new Uint8Array(6)]));
    store.seedCompleted("s1", "f3", new Blob([new Uint8Array(6)]));
    const getSpy = vi.spyOn(store, "getCompletedBlob");
    const exec = new SharedFileExecutor({
      store,
      onEvent: () => undefined,
      blobCacheMaxEntries: 2,
      blobCacheMaxBytes: 12,
    });

    await exec.ensureBlob("s1", "f1");
    await exec.ensureBlob("s1", "f2");
    // Touch f1 so f2 becomes LRU.
    expect(exec.cachedBlob("s1", "f1")?.size).toBe(6);
    await exec.ensureBlob("s1", "f3");

    // f2 evicted; f1 and f3 stay cached.
    expect(exec.cachedBlob("s1", "f2")).toBeUndefined();
    expect(exec.cachedBlob("s1", "f1")?.size).toBe(6);
    expect(exec.cachedBlob("s1", "f3")?.size).toBe(6);

    // Re-reading f2 fetches from store on demand.
    const reloaded = await exec.ensureBlob("s1", "f2");
    expect(reloaded?.size).toBe(6);
    expect(getSpy).toHaveBeenCalledTimes(4);
  });

  it("handleDeleteLocal and handleDeleteSession do not abort concurrent ensureBlob for unrelated files or sessions", async () => {
    const store = new MemorySharedFileStore();
    store.seedCompleted("s1", "f1", new Blob([new Uint8Array([1, 2, 3])]));
    store.seedCompleted("s1", "f2", new Blob([new Uint8Array([4, 5])]));
    store.seedCompleted("s2", "f3", new Blob([new Uint8Array([6, 7, 8, 9])]));

    const readStarted = deferred<void>();
    const releaseRead = deferred<void>();
    const origGet = store.getCompletedBlob.bind(store);
    vi.spyOn(store, "getCompletedBlob").mockImplementation(async (sid, fid) => {
      if (sid === "s1" && fid === "f1") {
        readStarted.resolve();
        await releaseRead.promise;
      }
      return origGet(sid, fid);
    });

    const exec = new SharedFileExecutor({ store, onEvent: () => undefined });
    const ensureF1 = exec.ensureBlob("s1", "f1");
    await readStarted.promise;

    // Delete unrelated file f2 in same session AND drop unrelated session s2 while f1 is reading.
    exec.handleDeleteLocal(create(SharedFileDeleteLocalEffectSchema, { sessionId: "s1", fileId: "f2" }));
    exec.handleDeleteSession(create(SharedFileDeleteSessionEffectSchema, { sessionId: "s2" }));
    await exec.whenIdle();

    releaseRead.resolve();
    const f1Blob = await ensureF1;
    expect(f1Blob?.size).toBe(3);
    expect(exec.cachedBlob("s1", "f1")?.size).toBe(3);
    expect(await store.getCompletedBlob("s1", "f2")).toBeUndefined();
    expect(await store.getCompletedBlob("s2", "f3")).toBeUndefined();
  });
});
