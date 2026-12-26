// @vitest-environment happy-dom
import { create } from "@bufbuild/protobuf";
import { demoMachines } from "./test/remote-fixture";
import { IDBFactory, IDBKeyRange } from "fake-indexeddb";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AttachmentExecutor } from "./attachment-executor";
import { MemoryAttachmentStore, WebAttachmentStore } from "./attachment-store";
import { CoreHost } from "./core/host";
import { LazyAttachmentStore } from "./core/host-media";
import { Remote } from "./remote";
import { ScreenTarget, type MediaEvent } from "./gen/remoteagent/core/v1/app_pb";
import { deferred, waitForScreen } from "./test/wait";
import {
  AttachmentHashFileEffectSchema,
  AttachmentIOErrorKind,
  AttachmentItemKind,
  AttachmentPrepareImageEffectSchema,
  AttachmentReadChunkEffectSchema,
  AttachmentReleaseLocalEffectSchema,
  DraftScopeKind,
  DraftScopeSchema,
  DraftStorageBucket,
  DraftStorageDeleteEffectSchema,
  DraftStorageListEffectSchema,
  DraftStorageReadEffectSchema,
  DraftStorageWriteEffectSchema,
} from "./gen/remoteagent/core/v1/attachments_pb";
import { ImageFormat } from "./gen/remoteagent/v1/event_pb";
import { ImageError } from "./images";
import { storedSecurity } from "./test/stored-security-fixture";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

const SESSION_SCOPE = create(DraftScopeSchema, {
  kind: DraftScopeKind.SESSION,
  id: "s1",
});

describe("AttachmentExecutor FIFO queue and platform I/O", () => {
  it("executes all storage-class effects strictly in global FIFO order", async () => {
    const store = new MemoryAttachmentStore();
    const order: string[] = [];
    let releaseFirstWrite!: () => void;
    const origWrite = store.write.bind(store);
    const origRead = store.read.bind(store);
    const origDelete = store.delete.bind(store);
    const origRelease = store.deleteLocalRefs.bind(store);
    let firstWrite = true;
    const firstWriteStarted = deferred<void>();
    store.write = async (...args) => {
      order.push("write:start:" + args[1]);
      if (firstWrite) {
        firstWrite = false;
        firstWriteStarted.resolve();
        await new Promise<void>((r) => { releaseFirstWrite = r; });
      }
      await origWrite(...args);
      order.push("write:end:" + args[1]);
    };
    store.read = async (...args) => {
      order.push("read:" + args[1]);
      return origRead(...args);
    };
    store.delete = async (...args) => {
      order.push("delete:" + args[1]);
      return origDelete(...args);
    };
    store.deleteLocalRefs = async (refs) => {
      order.push("release:" + refs.join(","));
      return origRelease(refs);
    };

    const events: MediaEvent["event"][] = [];
    const exec = new AttachmentExecutor({ store, onEvent: (ev) => events.push(ev) });
    const ref = exec.stagePickedBlob(new Blob(["abc"], { type: "text/plain" }));

    exec.handleDraftStorageWrite(
      create(DraftStorageWriteEffectSchema, {
        opId: 1n,
        bucket: DraftStorageBucket.DRAFT,
        key: "session:s1",
        data: new Uint8Array([1, 2, 3]),
        referencedRefs: [ref],
      }),
    );
    exec.handleDraftStorageRead(
      create(DraftStorageReadEffectSchema, { opId: 2n, bucket: DraftStorageBucket.DRAFT, key: "session:s1" }),
    );
    exec.handleDraftStorageDelete(
      create(DraftStorageDeleteEffectSchema, { bucket: DraftStorageBucket.OUTBOX, key: "out:s1:r1" }),
    );
    exec.handleReleaseLocal(create(AttachmentReleaseLocalEffectSchema, { refs: [ref] }));

    await firstWriteStarted.promise;
    expect(order).toEqual(["write:start:session:s1"]);
    releaseFirstWrite();
    await exec.whenIdle();

    expect(order).toEqual([
      "write:start:session:s1",
      "write:end:session:s1",
      "read:session:s1",
      "delete:out:s1:r1",
      `release:${ref}`,
    ]);
    expect(events.map((e) => e.case)).toEqual(["draftStorageWriteResult", "draftStorageReadResult"]);
    const readEv = events[1];
    expect(readEv.case).toBe("draftStorageReadResult");
    if (readEv.case === "draftStorageReadResult") {
      expect(readEv.value.opId).toBe(2n);
      expect(readEv.value.found).toBe(true);
      expect(readEv.value.data).toEqual(new Uint8Array([1, 2, 3]));
    }
    expect(await store.getLocalBlob(ref)).toBeUndefined();
  });

  it("reports STORAGE_FULL, CORRUPT_STORE, and local_refs on storage effects", async () => {
    const store = new MemoryAttachmentStore({ maxBytes: 8 });
    store.seedRecord(DraftStorageBucket.DRAFT, "session:bad", new Uint8Array([9]), true);
    store.seedBlob("orphan-1.bin", new Blob(["x"]));
    const events: MediaEvent["event"][] = [];
    const exec = new AttachmentExecutor({ store, onEvent: (ev) => events.push(ev) });

    exec.handleDraftStorageList(create(DraftStorageListEffectSchema, { opId: 10n }));
    exec.handleDraftStorageRead(
      create(DraftStorageReadEffectSchema, { opId: 11n, bucket: DraftStorageBucket.DRAFT, key: "session:bad" }),
    );
    exec.handleDraftStorageWrite(
      create(DraftStorageWriteEffectSchema, {
        opId: 12n,
        bucket: DraftStorageBucket.DRAFT,
        key: "session:big",
        data: new Uint8Array(64),
      }),
    );
    await exec.whenIdle();

    expect(events[0].case).toBe("draftStorageListed");
    if (events[0].case === "draftStorageListed") {
      expect(events[0].value.opId).toBe(10n);
      expect(events[0].value.entries).toHaveLength(1);
      expect(events[0].value.entries[0].corrupt).toBe(true);
      expect(events[0].value.localRefs).toContain("orphan-1.bin");
    }
    expect(events[1].case).toBe("draftStorageReadResult");
    if (events[1].case === "draftStorageReadResult") {
      expect(events[1].value.opId).toBe(11n);
      expect(events[1].value.errorKind).toBe(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_CORRUPT_STORE);
    }
    expect(events[2].case).toBe("draftStorageWriteResult");
    if (events[2].case === "draftStorageWriteResult") {
      expect(events[2].value.opId).toBe(12n);
      expect(events[2].value.ok).toBe(false);
      expect(events[2].value.errorKind).toBe(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_STORAGE_FULL);
    }
  });

  it("passes Core prepare limits without hardcoding and maps ImageError kinds", async () => {
    const store = new MemoryAttachmentStore();
    const calls: Array<{
      original: boolean;
      maxOriginalBytes: number;
      maxDimensionPx: number;
      maxCompressedBytes: number;
      maxSourceReadBytes: number;
      jpegQualities: readonly number[];
      shrinkPercent: number;
      minDimensionPx: number;
      transparentJpegFallback: boolean;
      originalReencodeJpegQuality: number;
    }> = [];
    let failWith: Error | undefined;
    const events: MediaEvent["event"][] = [];
    const exec = new AttachmentExecutor({
      store,
      onEvent: (ev) => events.push(ev),
      prepareImage: async (_blob, opts) => {
        calls.push(opts);
        if (failWith) throw failWith;
        return { bytes: new Uint8Array([0x89, 0x50, 0x4e, 0x47]), format: "png", width: 800, height: 600 };
      },
    });

    const srcRef = exec.stagePickedBlob(new Blob([new Uint8Array([1, 2, 3])], { type: "image/png" }));
    exec.handlePrepareImage(
      create(AttachmentPrepareImageEffectSchema, {
        opId: 21n,
        scope: SESSION_SCOPE,
        itemId: "att-1",
        sourceRef: srcRef,
        original: false,
        maxOriginalBytes: 20_971_520n,
        maxDimensionPx: 1600,
        maxCompressedBytes: 512_000n,
        maxSourceReadBytes: 83_886_080n,
        jpegQualities: [85, 75, 65, 55],
        shrinkPercent: 80,
        minDimensionPx: 800,
        transparentJpegFallback: true,
        originalReencodeJpegQuality: 95,
        thumbnailMaxDimensionPx: 256,
        thumbnailJpegQuality: 80,
        thumbnailSkipBytes: 65_536n,
      }),
    );
    await exec.whenIdle();

    expect(calls).toEqual([
      {
        original: false,
        maxOriginalBytes: 20_971_520,
        maxDimensionPx: 1600,
        maxCompressedBytes: 512_000,
        maxSourceReadBytes: 83_886_080,
        jpegQualities: [85, 75, 65, 55],
        shrinkPercent: 80,
        minDimensionPx: 800,
        transparentJpegFallback: true,
        originalReencodeJpegQuality: 95,
      },
    ]);
    const okEv = events.shift()!;
    expect(okEv.case).toBe("attachmentPrepareImageResult");
    if (okEv.case === "attachmentPrepareImageResult") {
      expect(okEv.value.opId).toBe(21n);
      expect(okEv.value.ok).toBe(true);
      expect(okEv.value.format).toBe(ImageFormat.PNG);
      expect(okEv.value.width).toBe(800);
      expect(okEv.value.height).toBe(600);
      expect(okEv.value.sizeBytes).toBe(4n);
      expect(okEv.value.sha256.byteLength).toBe(32);
      expect(okEv.value.preparedRef).toBeTruthy();
      expect(okEv.value.thumbRef).toBeTruthy();
      expect(okEv.value.preparedRef).not.toBe(okEv.value.thumbRef);
    }

    // Missing source -> SOURCE_MISSING + isReadingSource=true
    exec.handlePrepareImage(
      create(AttachmentPrepareImageEffectSchema, {
        opId: 22n,
        scope: SESSION_SCOPE,
        itemId: "att-2",
        sourceRef: "absent.png",
      }),
    );
    // Dimensions & CompressedTooLarge errors
    failWith = new ImageError("too_large", "too big", undefined, "dimensions");
    exec.handlePrepareImage(
      create(AttachmentPrepareImageEffectSchema, {
        opId: 23n,
        scope: SESSION_SCOPE,
        itemId: "att-3",
        sourceRef: srcRef,
      }),
    );
    await exec.whenIdle();
    failWith = new ImageError("too_large", "cannot compress under the budget", undefined, "compressed_too_large");
    exec.handlePrepareImage(
      create(AttachmentPrepareImageEffectSchema, {
        opId: 24n,
        scope: SESSION_SCOPE,
        itemId: "att-4",
        sourceRef: srcRef,
      }),
    );
    await exec.whenIdle();

    const missEv = events.find((e) => e.case === "attachmentPrepareImageResult" && e.value.opId === 22n);
    expect(missEv?.case === "attachmentPrepareImageResult" && missEv.value.errorKind).toBe(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_MISSING);
    expect(missEv?.case === "attachmentPrepareImageResult" && missEv.value.isReadingSource).toBe(true);

    const dimEv = events.find((e) => e.case === "attachmentPrepareImageResult" && e.value.opId === 23n);
    expect(dimEv?.case === "attachmentPrepareImageResult" && dimEv.value.errorKind).toBe(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_DIMENSIONS);

    const compEv = events.find((e) => e.case === "attachmentPrepareImageResult" && e.value.opId === 24n);
    expect(compEv?.case === "attachmentPrepareImageResult" && compEv.value.errorKind).toBe(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_COMPRESSED_TOO_LARGE);
  });

  it("hashes files streamingly (including 0-byte files & video duration) and reads exact chunks", async () => {
    const store = new MemoryAttachmentStore();
    const events: MediaEvent["event"][] = [];
    const exec = new AttachmentExecutor({
      store,
      onEvent: (ev) => events.push(ev),
      probeVideoDurationMs: async () => 12_345,
    });

    const payload = new Uint8Array([10, 20, 30, 40, 50, 60]);
    const fileRef = exec.stagePickedBlob(new Blob([payload], { type: "video/mp4" }));
    const emptyRef = exec.stagePickedBlob(new Blob([], { type: "text/plain" }));

    exec.handleHashFile(
      create(AttachmentHashFileEffectSchema, {
        opId: 31n,
        scope: SESSION_SCOPE,
        itemId: "f1",
        sourceRef: fileRef,
        maxBytes: 100n,
        isVideo: true,
      }),
    );
    exec.handleHashFile(
      create(AttachmentHashFileEffectSchema, {
        opId: 32n,
        scope: SESSION_SCOPE,
        itemId: "f2",
        sourceRef: emptyRef,
        maxBytes: 100n,
        isVideo: false,
      }),
    );
    exec.handleHashFile(
      create(AttachmentHashFileEffectSchema, {
        opId: 33n,
        scope: SESSION_SCOPE,
        itemId: "f3",
        sourceRef: fileRef,
        maxBytes: 3n,
        isVideo: false,
      }),
    );
    await exec.whenIdle();

    const h1 = events.find((e) => e.case === "attachmentHashFileResult" && e.value.opId === 31n);
    expect(h1?.case === "attachmentHashFileResult" && h1.value.ok).toBe(true);
    expect(h1?.case === "attachmentHashFileResult" && h1.value.sizeBytes).toBe(6n);
    expect(h1?.case === "attachmentHashFileResult" && h1.value.sha256.byteLength).toBe(32);
    expect(h1?.case === "attachmentHashFileResult" && h1.value.hasDuration).toBe(true);
    expect(h1?.case === "attachmentHashFileResult" && h1.value.durationMs).toBe(12_345n);

    const h2 = events.find((e) => e.case === "attachmentHashFileResult" && e.value.opId === 32n);
    expect(h2?.case === "attachmentHashFileResult" && h2.value.ok).toBe(true);
    expect(h2?.case === "attachmentHashFileResult" && h2.value.sizeBytes).toBe(0n);

    const h3 = events.find((e) => e.case === "attachmentHashFileResult" && e.value.opId === 33n);
    expect(h3?.case === "attachmentHashFileResult" && h3.value.ok).toBe(false);
    expect(h3?.case === "attachmentHashFileResult" && h3.value.errorKind).toBe(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_FILE_TOO_LARGE);

    // Chunk read exact slice & SOURCE_CHANGED when underlying file shrinks
    exec.handleReadChunk(
      create(AttachmentReadChunkEffectSchema, {
        opId: 41n,
        scope: SESSION_SCOPE,
        itemId: "f1",
        kind: AttachmentItemKind.FILE,
        sourceRef: fileRef,
        offset: 2n,
        length: 3,
        expectedSizeBytes: 6n,
      }),
    );
    await exec.whenIdle();
    const c1 = events.find((e) => e.case === "attachmentReadChunkResult" && e.value.opId === 41n);
    expect(c1?.case === "attachmentReadChunkResult" && c1.value.ok).toBe(true);
    expect(c1?.case === "attachmentReadChunkResult" && c1.value.data).toEqual(new Uint8Array([30, 40, 50]));

    store.seedBlob(fileRef, new Blob([new Uint8Array([1])]));
    exec.handleReadChunk(
      create(AttachmentReadChunkEffectSchema, {
        opId: 42n,
        scope: SESSION_SCOPE,
        itemId: "f1",
        kind: AttachmentItemKind.FILE,
        sourceRef: fileRef,
        offset: 0n,
        length: 6,
        expectedSizeBytes: 6n,
      }),
    );
    await exec.whenIdle();
    const c2 = events.find((e) => e.case === "attachmentReadChunkResult" && e.value.opId === 42n);
    expect(c2?.case === "attachmentReadChunkResult" && c2.value.ok).toBe(false);
    expect(c2?.case === "attachmentReadChunkResult" && c2.value.errorKind).toBe(AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_CHANGED);
  });

  it("WebAttachmentStore persists encrypted records in IDB and falls back to memory when OPFS is unavailable", async () => {
    const f = await storedSecurity();
    vi.stubGlobal("IDBKeyRange", IDBKeyRange);
    const idb = indexedDB as unknown as IDBFactory;
    const store = new WebAttachmentStore({ server: "https://relay.example.com", deviceId: f.memberID }, idb);
    const opfsOk = await store.probe();
    expect(opfsOk).toBe(false);
    expect(store.hasPersistedPreparedImages).toBe(false);

    const ref = store.stageBlob(new Blob(["hello"], { type: "text/plain" }));
    await store.write(DraftStorageBucket.DRAFT, "session:s1", new Uint8Array([7, 8, 9]), [ref]);
    await store.write(DraftStorageBucket.OUTBOX, "out:s1:r1", new Uint8Array([4, 5]), [ref]);

    // A fresh WebAttachmentStore instance reads back the persisted encrypted IDB records.
    const store2 = new WebAttachmentStore({ server: "https://relay.example.com", deviceId: f.memberID }, idb);
    const listed = await store2.list();
    expect(listed.entries.map((e) => [e.bucket, e.key, e.corrupt]).sort()).toEqual([
      [DraftStorageBucket.DRAFT, "session:s1", false],
      [DraftStorageBucket.OUTBOX, "out:s1:r1", false],
    ]);
    const readBack = await store2.read(DraftStorageBucket.DRAFT, "session:s1");
    expect(readBack).toEqual({ found: true, data: new Uint8Array([7, 8, 9]) });

    await store2.clearAll();
    expect((await store2.list()).entries).toHaveLength(0);
  });

  it("real-Core smoke: prepares, chunk-uploads, sends via Outbox, restores Draft & Outbox across reload, and GCs orphan blobs", async () => {
    const { DemoRemote } = await import("./dev/demo");
    const { getCoreHost, sessionDraftScope } = await import("./core/host");
    const { CommandResultSchema } = await import("./gen/remoteagent/v1/remote_pb");

    const sharedStore = new MemoryAttachmentStore();
    const orphanRef = sharedStore.stageBlob(new Blob(["orphan-bytes"]));
    await sharedStore.write(DraftStorageBucket.DRAFT, "session:orphan-seed", new Uint8Array([1]));
    await sharedStore.delete(DraftStorageBucket.DRAFT, "session:orphan-seed");

    const r1 = DemoRemote.create(new URLSearchParams(), async () => undefined, sharedStore);
    r1.prepareImageOverride = async () => ({
      bytes: new Uint8Array([0x89, 0x50, 0x4e, 0x47, 1, 2, 3, 4]),
      format: "png",
      width: 16,
      height: 12,
      thumbBytes: new Uint8Array([0x89, 0x50, 0x4e, 0x47]),
    });
    const uploadedCmds: string[] = [];
    const origMachine = r1.machineCommand.bind(r1);
    r1.machineCommand = async (m, cmd, slot) => {
      if (cmd?.case) uploadedCmds.push(cmd.case);
      return origMachine(m, cmd, slot);
    };
    let sendResolve!: () => void;
    const sendBlocked = new Promise<void>((res) => {
      sendResolve = res;
    });
    let sentImageIds: string[] = [];
    let sentFileIds: string[] = [];
    const sendEntered = deferred<void>();
    r1.command = async (_sid, cmd) => {
      if (cmd?.case === "send") {
        sentImageIds = [...(cmd.value.imageIds ?? [])];
        sentFileIds = [...(cmd.value.fileIds ?? [])];
        sendEntered.resolve();
        await sendBlocked;
      }
      return create(CommandResultSchema);
    };

    try {
      const host1 = getCoreHost(r1);
      await host1.warmLocalCache("");
      r1.start();
      // Enable file uploads on mac
      const dm = (r1 as unknown as { demoMachines: Map<string, { meta?: { capabilities?: { fileUpload: boolean } } }> }).demoMachines.get("mac")!;
      dm.meta!.capabilities!.fileUpload = true;
      demoMachines(r1).get("mac")!.meta!.capabilities!.fileUpload = true;
      (r1 as unknown as { syncDemoToCore(): void }).syncDemoToCore();

      // Draft 1: session s-idle with image + file, then send (leaves Outbox in flight)
      const s1 = sessionDraftScope("s-idle");
      host1.draftOpen(s1, "mac");
      await host1.attachments.whenIdle();
      host1.draftSetText(s1, "send with image and file");
      const imgFile = new File(["img-src"], "pic.png", { type: "image/png" });
      const txtFile = new File(["hello-file"], "notes.txt", { type: "text/plain" });
      host1.stageAndAddDraftItems(
        s1,
        [
          { file: imgFile, name: imgFile.name, mimeType: imgFile.type, sizeBytes: imgFile.size },
          { file: txtFile, name: txtFile.name, mimeType: txtFile.type, sizeBytes: txtFile.size },
        ],
        false,
      );
      await waitForScreen(host1, ScreenTarget.ATTACHMENT_DRAFT, () => {
        const d = host1.viewAttachmentDraft(s1).draft;
        return d?.canSend === true && d.items.length === 2;
      });
      expect(uploadedCmds).toContain("beginBlobWrite");
      expect(uploadedCmds).toContain("writeBlobChunk");
      expect(uploadedCmds).toContain("commitBlobWrite");

      host1.draftSendSession("s-idle", 1);
      await sendEntered.promise;
      expect(sentImageIds).toHaveLength(1);
      expect(sentFileIds).toHaveLength(1);

      // Draft 2: session s-run unsent draft persisted across reload
      const s2 = sessionDraftScope("s-run");
      host1.draftOpen(s2, "mac");
      await host1.attachments.whenIdle();
      host1.draftSetText(s2, "persisted draft text");
      const img2 = new File(["img-2"], "keep.png", { type: "image/png" });
      host1.stageAndAddDraftItems(
        s2,
        [{ file: img2, name: img2.name, mimeType: img2.type, sizeBytes: img2.size }],
        false,
      );
      await waitForScreen(host1, ScreenTarget.ATTACHMENT_DRAFT, () => {
        const d = host1.viewAttachmentDraft(s2).draft;
        return d?.canSend === true && d.items.length === 1;
      });
      await host1.attachments.whenIdle();

      // Reload into a brand-new CoreHost sharing the same AttachmentStore
      const r2 = DemoRemote.create(new URLSearchParams(), async () => undefined, sharedStore);
      r2.prepareImageOverride = r1.prepareImageOverride;
      try {
        const host2 = getCoreHost(r2);
        await host2.warmLocalCache("");
        r2.start();
        // Open draft immediately while startup scan is still in flight (must not duplicate text).
        host2.draftOpen(s2, "mac");
        await host2.attachments.whenIdle();

        // Orphan blob from before reload should have been GC'd by Core's startup scan
        expect(await sharedStore.getLocalBlob(orphanRef)).toBeUndefined();

        // Persisted draft for s-run is restored with text + 1 image (not duplicated!)
        const restoredDraft = host2.viewAttachmentDraft(s2).draft!;
        expect(restoredDraft.text).toBe("persisted draft text");
        expect(restoredDraft.items).toHaveLength(1);

        // Pending Outbox for s-idle is restored into pending tray
        const restoredTray = host2.viewSession("s-idle").composer?.pendingTray?.orderedItems ?? [];
        expect(restoredTray.some((it) => it.text === "send with image and file" && it.localAttachments.length === 2)).toBe(true);
      } finally {
        r2.dispose();
      }
    } finally {
      sendResolve();
      r1.dispose();
    }
  });

  it("WebAttachmentStore encrypts OPFS blobs in 256 KiB AES-GCM chunks bound to ref, decrypts slices in O(1), and avoids pinning prepared blobs in RAM", async () => {
    const f = await storedSecurity();
    vi.stubGlobal("IDBKeyRange", IDBKeyRange);
    const idb = indexedDB as unknown as IDBFactory;

    // Minimal in-memory fake OPFS directory that tracks slice reads to prove O(1) range decryption.
    const rawFiles = new Map<string, Uint8Array>();
    const sliceReads: Array<[number, number]> = [];
    const makeFileHandle = (name: string) => ({
      kind: "file" as const,
      name,
      async createWritable() {
        const chunks: Uint8Array[] = [];
        return {
          async write(data: Uint8Array) {
            chunks.push(new Uint8Array(data));
          },
          async close() {
            const total = chunks.reduce((n, c) => n + c.byteLength, 0);
            const merged = new Uint8Array(total);
            let off = 0;
            for (const c of chunks) {
              merged.set(c, off);
              off += c.byteLength;
            }
            rawFiles.set(name, merged);
          },
          async abort() {
            chunks.length = 0;
          },
        };
      },
      async move(newName: string) {
        const prev = rawFiles.get(name);
        if (prev) {
          rawFiles.set(newName, prev);
          rawFiles.delete(name);
        }
      },
      async getFile() {
        const bytes = rawFiles.get(name);
        if (!bytes) {
          const err = new Error("missing");
          err.name = "NotFoundError";
          throw err;
        }
        const backing = new Blob([bytes as Uint8Array<ArrayBuffer>]);
        return {
          size: backing.size,
          type: "",
          slice(start?: number, end?: number) {
            const s = start ?? 0;
            const e = end ?? backing.size;
            sliceReads.push([s, e]);
            return backing.slice(s, e);
          },
          arrayBuffer: () => backing.arrayBuffer(),
        } as unknown as File;
      },
    });
    const blobsDir = {
      kind: "directory" as const,
      name: "blobs",
      async getFileHandle(name: string, opts?: { create?: boolean }) {
        if (!opts?.create && !rawFiles.has(name)) {
          const err = new Error("missing");
          err.name = "NotFoundError";
          throw err;
        }
        return makeFileHandle(name);
      },
      async removeEntry(name: string) {
        rawFiles.delete(name);
      },
      async *entries() {
        for (const name of rawFiles.keys()) {
          yield [name, { kind: "file" as const, name }] as [string, FileSystemHandle];
        }
      },
    };
    const rootDir = {
      kind: "directory" as const,
      name: "root",
      async getDirectoryHandle() {
        return {
          kind: "directory" as const,
          name: "remote-agent-attachments",
          async getDirectoryHandle() {
            return blobsDir;
          },
        };
      },
      async removeEntry() {
        rawFiles.clear();
      },
    } as unknown as FileSystemDirectoryHandle;

    const acct = { server: "https://relay.example.com", deviceId: f.memberID };
    const store1 = new WebAttachmentStore(acct, idb, async () => rootDir);
    expect(await store1.probe()).toBe(true);
    expect(store1.hasPersistedPreparedImages).toBe(true);

    // 600 KiB payload spanning 3 encrypted chunks (256 KiB + 256 KiB + 88 KiB) with recognizable marker.
    const plain = new Uint8Array(600 * 1024);
    for (let i = 0; i < plain.length; i++) plain[i] = (i * 31 + 7) & 0xff;
    const marker = new TextEncoder().encode("TOP-SECRET-PLAINTEXT-MARKER");
    plain.set(marker, 1024);

    const ref = await store1.putLocalBlob(plain, { mimeType: "application/octet-stream", ext: "bin" });
    const rawOnDisk = rawFiles.get(ref)!;
    expect(rawOnDisk).toBeDefined();
    // Header starts with "RAB1" and ciphertext MUST NOT contain plaintext marker!
    expect(new TextDecoder().decode(rawOnDisk.subarray(0, 4))).toBe("RAB1");
    expect(new TextDecoder("latin1").decode(rawOnDisk)).not.toContain("TOP-SECRET-PLAINTEXT-MARKER");

    // Reload into a fresh WebAttachmentStore sharing IDB + OPFS -> decrypts with persisted non-extractable key.
    const store2 = new WebAttachmentStore(acct, idb, async () => rootDir);
    expect(await store2.probe()).toBe(true);

    // O(1) range read crossing chunk 0 -> chunk 1 boundary must NOT read chunk 2!
    sliceReads.length = 0;
    const sliceRes = await store2.readLocalSlice(ref, 256 * 1024 - 16, 48, plain.length);
    expect(sliceRes.kind).toBe("ok");
    if (sliceRes.kind === "ok") {
      expect(sliceRes.data).toEqual(plain.subarray(256 * 1024 - 16, 256 * 1024 + 32));
    }
    // Header (16B) + chunk 0 + chunk 1 only (total bytes read < raw file size).
    const totalSliceBytes = sliceReads.reduce((acc, [s, e]) => acc + (e - s), 0);
    expect(totalSliceBytes).toBeLessThan(rawOnDisk.byteLength);

    // Streaming hash over encrypted OPFS matches exact SHA-256 of plaintext.
    const hashed = await store2.hashLocalBlob(ref, plain.length + 1);
    expect(hashed.kind).toBe("ok");
    if (hashed.kind === "ok") {
      expect(hashed.sizeBytes).toBe(plain.length);
      const expectedSha = new Uint8Array(await crypto.subtle.digest("SHA-256", plain));
      expect(hashed.sha256).toEqual(expectedSha);
    }

    // Renaming the encrypted file to a different ref breaks AAD ref binding -> rejected!
    rawFiles.set("att_renamed.bin", rawOnDisk.slice());
    expect((await store2.readLocalSlice("att_renamed.bin", 0, 16, plain.length)).kind).toBe("changed");
    expect(await store2.getLocalBlob("att_renamed.bin")).toBeUndefined();

    // Tampering a ciphertext byte breaks GCM auth -> rejected!
    const tampered = rawOnDisk.slice();
    tampered[40] ^= 0xff;
    rawFiles.set("att_tampered.bin", tampered);
    expect((await store2.readLocalSlice("att_tampered.bin", 0, 16, plain.length)).kind).toBe("changed");

    // L8: handlePrepareImage on OPFS-backed store caches thumbRef only, NOT full preparedBlob in RAM.
    const prepEvents: MediaEvent["event"][] = [];
    const exec = new AttachmentExecutor({
      store: store2,
      onEvent: (ev) => prepEvents.push(ev),
      prepareImage: async () => ({
        bytes: new Uint8Array([0x89, 0x50, 0x4e, 0x47, 9, 8, 7, 6]),
        format: "png",
        width: 32,
        height: 24,
      }),
    });
    const srcRef = exec.stagePickedBlob(new Blob([new Uint8Array([1, 2, 3])], { type: "image/png" }));
    exec.handlePrepareImage(
      create(AttachmentPrepareImageEffectSchema, {
        opId: 91n,
        scope: SESSION_SCOPE,
        itemId: "img-opfs",
        sourceRef: srcRef,
        original: false,
        maxOriginalBytes: 20_971_520n,
        maxDimensionPx: 2048,
        maxCompressedBytes: 921_600n,
      }),
    );
    await exec.whenIdle();
    const prepEv = prepEvents.find((e) => e.case === "attachmentPrepareImageResult" && e.value.opId === 91n);
    expect(prepEv?.case === "attachmentPrepareImageResult" && prepEv.value.ok).toBe(true);
    if (prepEv?.case === "attachmentPrepareImageResult") {
      expect(exec.cachedBlob(prepEv.value.thumbRef)).toBeDefined();
      expect(exec.cachedBlob(prepEv.value.preparedRef)).toBeUndefined();
      // Viewer can still lazily decrypt preparedRef on demand via ensureBlob!
      const loaded = await exec.ensureBlob(prepEv.value.preparedRef);
      expect(new Uint8Array(await loaded!.arrayBuffer())).toEqual(new Uint8Array([0x89, 0x50, 0x4e, 0x47, 9, 8, 7, 6]));
    }

    await store2.clearAll();
    expect(rawFiles.size).toBe(0);
  });

  it("clearEpoch prevents in-flight prepareImage from leaving orphan blobs after clearAll (M2)", async () => {
    const store = new MemoryAttachmentStore();
    const events: MediaEvent["event"][] = [];
    let releasePrepare!: () => void;
    const prepareGate = new Promise<void>((res) => {
      releasePrepare = res;
    });
    const exec = new AttachmentExecutor({
      store,
      onEvent: (ev) => events.push(ev),
      prepareImage: async () => {
        await prepareGate;
        return { bytes: new Uint8Array([1, 2, 3, 4]), format: "jpeg", width: 10, height: 10 };
      },
    });
    const srcRef = exec.stagePickedBlob(new Blob([new Uint8Array([9, 9])], { type: "image/jpeg" }));
    exec.handlePrepareImage(
      create(AttachmentPrepareImageEffectSchema, {
        opId: 101n,
        scope: SESSION_SCOPE,
        itemId: "img-clear-race",
        sourceRef: srcRef,
        original: false,
        maxOriginalBytes: 20_971_520n,
        maxDimensionPx: 2048,
        maxCompressedBytes: 921_600n,
      }),
    );
    // Clear runs while prepareImage is still in flight; then prepare finishes.
    exec.handleDraftStorageClearAll();
    releasePrepare();
    await exec.whenIdle();

    expect((await store.list()).localRefs).toEqual([]);
    const res = events.filter((e) => e.case === "attachmentPrepareImageResult" && e.value.opId === 101n);
    expect(res).toHaveLength(1);
    expect(res[0]?.case === "attachmentPrepareImageResult" && res[0].value.ok).toBe(false);
  });

  it("delivers each op_id at most once even if onEvent throws (L2) and maps NotReadableError/NotFoundError on readChunk (L6)", async () => {
    const store = new MemoryAttachmentStore();
    let deliverCount = 0;
    const execThrowing = new AttachmentExecutor({
      store,
      onEvent: () => {
        deliverCount++;
        throw new Error("boom in core");
      },
      prepareImage: async () => ({ bytes: new Uint8Array([1, 2, 3]), format: "png", width: 8, height: 8 }),
    });
    const srcRef = execThrowing.stagePickedBlob(new Blob([new Uint8Array([1])], { type: "image/png" }));
    execThrowing.handlePrepareImage(
      create(AttachmentPrepareImageEffectSchema, {
        opId: 201n,
        scope: SESSION_SCOPE,
        itemId: "img-once",
        sourceRef: srcRef,
        original: false,
        maxOriginalBytes: 20_971_520n,
        maxDimensionPx: 2048,
        maxCompressedBytes: 921_600n,
      }),
    );
    await execThrowing.whenIdle();
    expect(deliverCount).toBe(1);

    // L6: NotReadableError -> SOURCE_CHANGED, NotFoundError -> SOURCE_MISSING.
    const events: MediaEvent["event"][] = [];
    const flakyStore = new MemoryAttachmentStore();
    const refA = flakyStore.stageBlob(new Blob(["abc"]));
    const refB = flakyStore.stageBlob(new Blob(["def"]));
    flakyStore.readLocalSlice = async (ref) => {
      const err = new Error("disk error");
      err.name = ref === refA ? "NotReadableError" : "NotFoundError";
      throw err;
    };
    const exec2 = new AttachmentExecutor({ store: flakyStore, onEvent: (ev) => events.push(ev) });
    exec2.handleReadChunk(
      create(AttachmentReadChunkEffectSchema, {
        opId: 202n,
        scope: SESSION_SCOPE,
        itemId: "f-a",
        kind: AttachmentItemKind.FILE,
        sourceRef: refA,
        offset: 0n,
        length: 3,
        expectedSizeBytes: 3n,
      }),
    );
    exec2.handleReadChunk(
      create(AttachmentReadChunkEffectSchema, {
        opId: 203n,
        scope: SESSION_SCOPE,
        itemId: "f-b",
        kind: AttachmentItemKind.FILE,
        sourceRef: refB,
        offset: 0n,
        length: 3,
        expectedSizeBytes: 3n,
      }),
    );
    await exec2.whenIdle();
    const rA = events.find((e) => e.case === "attachmentReadChunkResult" && e.value.opId === 202n);
    const rB = events.find((e) => e.case === "attachmentReadChunkResult" && e.value.opId === 203n);
    expect(rA?.case === "attachmentReadChunkResult" && rA.value.errorKind).toBe(
      AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_CHANGED,
    );
    expect(rB?.case === "attachmentReadChunkResult" && rB.value.errorKind).toBe(
      AttachmentIOErrorKind.ATTACHMENT_IO_ERROR_KIND_SOURCE_MISSING,
    );
  });

  it("Web Locks gives exclusive ownership to first tab; second tab skips scan/tmp-delete/GC and shows Core notice (M5), purges legacy composer/* (L3), and reports mid-session OPFS degradation (L7)", async () => {
    const f = await storedSecurity();
    vi.stubGlobal("IDBKeyRange", IDBKeyRange);
    const idb = indexedDB as unknown as IDBFactory;

    // Seed legacy pre-3C-1 composer/* entries in IDB META to verify L3 purge.
    await new Promise<void>((resolve, reject) => {
      const open = idb.open("remote-agent-security-v4", 1);
      open.onsuccess = () => {
        const db = open.result;
        const tx = db.transaction("meta", "readwrite");
        tx.objectStore("meta").put({ legacy: true }, "local-content:composer/s1");
        tx.objectStore("meta").put({ legacy: true }, "local-content:composer/s1/img1");
        tx.oncomplete = () => {
          db.close();
          resolve();
        };
        tx.onerror = () => reject(tx.error);
      };
      open.onerror = () => reject(open.error);
    });

    // Shared in-memory LockManager simulating two browser tabs competing for the same lock.
    const heldLocks = new Set<string>();
    const fakeLocks: Pick<LockManager, "request"> = {
      request: ((name: string, opts: LockOptions, cb: (lock: Lock | null) => Promise<unknown>) => {
        if (opts.ifAvailable && heldLocks.has(name)) {
          return Promise.resolve(cb(null));
        }
        heldLocks.add(name);
        return Promise.resolve(cb({ name, mode: "exclusive" })).finally(() => {
          heldLocks.delete(name);
        });
      }) as LockManager["request"],
    };

    const rawFiles = new Map<string, Uint8Array>();
    rawFiles.set("att_inflight.bin.tmp", new Uint8Array([1, 2, 3]));
    let failWrites = false;
    const makeOpfsRoot = (): FileSystemDirectoryHandle => {
      const blobsDir = {
        kind: "directory" as const,
        name: "blobs",
        async getFileHandle(name: string, opts?: { create?: boolean }) {
          if (failWrites && name !== ".probe") throw new Error("opfs disk error");
          if (!opts?.create && !rawFiles.has(name)) {
            const err = new Error("missing");
            err.name = "NotFoundError";
            throw err;
          }
          return {
            kind: "file" as const,
            name,
            async createWritable() {
              if (failWrites) throw new Error("opfs write error");
              const chunks: Uint8Array[] = [];
              return {
                async write(d: Uint8Array) { chunks.push(new Uint8Array(d)); },
                async close() {
                  const total = chunks.reduce((n, c) => n + c.byteLength, 0);
                  const merged = new Uint8Array(total);
                  let off = 0;
                  for (const c of chunks) { merged.set(c, off); off += c.byteLength; }
                  rawFiles.set(name, merged);
                },
                async abort() {},
              };
            },
            async move(newName: string) {
              const prev = rawFiles.get(name);
              if (prev) { rawFiles.set(newName, prev); rawFiles.delete(name); }
            },
            async getFile() {
              const bytes = rawFiles.get(name)!;
              return new Blob([bytes as Uint8Array<ArrayBuffer>]) as unknown as File;
            },
          };
        },
        async removeEntry(name: string) { rawFiles.delete(name); },
        async *entries() {
          for (const name of rawFiles.keys()) yield [name, { kind: "file" as const, name }] as [string, FileSystemHandle];
        },
      };
      return {
        kind: "directory" as const,
        name: "root",
        async getDirectoryHandle() {
          return {
            kind: "directory" as const,
            name: "remote-agent-attachments",
            async getDirectoryHandle() { return blobsDir; },
          };
        },
        async removeEntry() { rawFiles.clear(); },
      } as unknown as FileSystemDirectoryHandle;
    };

    const acct = { server: "https://relay.example.com", deviceId: f.memberID };
    const storeA = new WebAttachmentStore(acct, idb, async () => makeOpfsRoot(), fakeLocks);
    const storeB = new WebAttachmentStore(acct, idb, async () => makeOpfsRoot(), fakeLocks);

    // Tab A acquires lock; Tab B does not.
    expect(await storeA.acquireStorageLock()).toBe(true);
    expect(await storeB.acquireStorageLock()).toBe(false);
    expect(storeA.storageOwned).toBe(true);
    expect(storeB.storageOwned).toBe(false);
    expect(storeB.hasPersistedPreparedImages).toBe(false);

    // Tab B list() must NOT delete Tab A's .tmp file or touch OPFS/IDB!
    const listB = await storeB.list();
    expect(listB).toEqual({ entries: [], localRefs: [] });
    expect(rawFiles.has("att_inflight.bin.tmp")).toBe(true);

    // Wire Tab B to a real CoreHost: Core receives storageLockedByOther=true and surfaces localized notice.
    const { CoreHost, sessionDraftScope } = await import("./core/host");
    const hostB = new CoreHost(undefined, { attachmentStore: storeB });
    try {
      const s = sessionDraftScope("s-tab-b");
      hostB.draftOpen(s);
      const dv = hostB.viewAttachmentDraft(s).draft!;
      expect(dv.bannerText?.key).toBe("attachment.other_tab_owns_storage");
      expect(dv.bannerIsError).toBe(true);
    } finally {
      hostB.dispose();
    }

    // Tab A's list() cleans .tmp AND purges legacy local-content:composer/* keys (L3).
    expect(await storeA.probe()).toBe(true);
    await storeA.list();
    expect(rawFiles.has("att_inflight.bin.tmp")).toBe(false);
    const remainingLegacy = await new Promise<number>((resolve, reject) => {
      const open = idb.open("remote-agent-security-v4", 1);
      open.onsuccess = () => {
        const db = open.result;
        const tx = db.transaction("meta", "readonly");
        const req = tx.objectStore("meta").getAllKeys(IDBKeyRange.bound("local-content:composer", "local-content:composer\uffff"));
        req.onsuccess = () => { db.close(); resolve(req.result.length); };
        req.onerror = () => reject(req.error);
      };
      open.onerror = () => reject(open.error);
    });
    expect(remainingLegacy).toBe(0);

    // L7: Mid-session OPFS write error fires onOpfsDegraded so CoreHost updates Core config.
    let degradedCount = 0;
    storeA.onOpfsDegraded = () => { degradedCount++; };
    failWrites = true;
    const memRef = await storeA.putLocalBlob(new Uint8Array([4, 5, 6]), { mimeType: "image/png", ext: "png" });
    expect(degradedCount).toBe(1);
    expect(storeA.hasPersistedPreparedImages).toBe(false);
    expect(storeA.peekMemoryBlob(memRef)).toBeDefined();

    // Releasing Tab A's lock lets another tab acquire ownership.
    storeA.releaseStorageLock();
    await Promise.resolve();
    const storeC = new WebAttachmentStore(acct, idb, async () => makeOpfsRoot(), fakeLocks);
    expect(await storeC.acquireStorageLock()).toBe(true);
    storeC.releaseStorageLock();
  });

  it("keeps image codecs out of attachment-executor's static import graph", async () => {
    const { readFileSync } = await import("node:fs");
    const src = readFileSync("src/attachment-executor.ts", "utf8");
    expect(src).not.toMatch(/^\s*import\b[^;]*from\s+["']\.\/(images|imagecodec\/jpeg)["']/m);
  });

  it("keeps attachment-store out of host-media's static value import graph", async () => {
    const { readFileSync } = await import("node:fs");
    const src = readFileSync("src/core/host-media.ts", "utf8");
    expect(src).not.toMatch(/^\s*import\s+(?!type\b)[^;]*from\s+["']\.\.\/attachment-store["']/m);
  });

  it("resets LazyAttachmentStore on detach, releases old Web Lock after drain, and rebinds to new account", async () => {
    const idb = new IDBFactory();
    vi.stubGlobal("indexedDB", idb);
    const heldLocks = new Set<string>();
    const requestedLocks: string[] = [];
    const releasedLocks: string[] = [];
    let probeCount = 0;

    const fakeLocks: Pick<LockManager, "request"> = {
      request(name: string, optsOrCb: unknown, maybeCb?: unknown) {
        const cb = (typeof optsOrCb === "function" ? optsOrCb : maybeCb) as (lock: Lock | null) => Promise<void> | void;
        requestedLocks.push(name);
        if (heldLocks.has(name)) return Promise.resolve(cb(null));
        heldLocks.add(name);
        return Promise.resolve(cb({ name, mode: "exclusive" } as Lock)).finally(() => {
          heldLocks.delete(name);
          releasedLocks.push(name);
        });
      },
    };

    const opfsFiles = new Map<string, Uint8Array>();
    const makeBlobsDir = (): FileSystemDirectoryHandle => ({
      kind: "directory",
      name: "blobs",
      async getFileHandle(name: string, opts?: { create?: boolean }) {
        if (!opfsFiles.has(name)) {
          if (!opts?.create) {
            const err = new Error("missing");
            err.name = "NotFoundError";
            throw err;
          }
          if (name === ".probe") probeCount++;
          opfsFiles.set(name, new Uint8Array());
        }
        return {
          kind: "file",
          name,
          async createWritable() {
            return { write: async () => undefined, close: async () => undefined, abort: async () => undefined };
          },
          async getFile() {
            return new File([new Uint8Array(opfsFiles.get(name) ?? [])], name);
          },
        } as unknown as FileSystemFileHandle;
      },
      async removeEntry(name: string) { opfsFiles.delete(name); },
      async *entries() { for (const k of opfsFiles.keys()) yield [k, { kind: "file", name: k }]; },
    } as unknown as FileSystemDirectoryHandle);

    const makeRoot = (): FileSystemDirectoryHandle => ({
      kind: "directory",
      name: "",
      async getDirectoryHandle(name: string) {
        if (name === "remote-agent-attachments") {
          return {
            kind: "directory",
            name,
            async getDirectoryHandle() { return makeBlobsDir(); },
          } as unknown as FileSystemDirectoryHandle;
        }
        return makeBlobsDir();
      },
      async removeEntry() { opfsFiles.clear(); },
    } as unknown as FileSystemDirectoryHandle);

    vi.stubGlobal("navigator", {
      locks: fakeLocks,
      storage: { getDirectory: async () => makeRoot() },
      userAgent: "TestAgent",
      onLine: true,
    });

    class AccountRemote extends Remote {
      constructor(server: string, deviceId: string) {
        super({ server, deviceId });
      }
      override securityConfig() { return undefined; }
    }

    const host = new CoreHost(undefined);
    try {
      const remoteA = new AccountRemote("https://a.example.com", "dev-a");
      host.attachRemote(remoteA);
      await host.media.acquireAndProbeStorage();
      expect(heldLocks.has("ra-draft-owner:https://a.example.com:dev-a")).toBe(true);
      expect(probeCount).toBe(1);

      // Detach account A and immediately attach account B + acquireAndProbeStorage.
      host.detachRemote();
      const remoteB = new AccountRemote("https://b.example.com", "dev-b");
      host.attachRemote(remoteB);
      await host.media.acquireAndProbeStorage();

      expect(releasedLocks).toContain("ra-draft-owner:https://a.example.com:dev-a");
      expect(heldLocks.has("ra-draft-owner:https://a.example.com:dev-a")).toBe(false);
      expect(heldLocks.has("ra-draft-owner:https://b.example.com:dev-b")).toBe(true);
      expect(probeCount).toBe(2);
      expect(requestedLocks).toEqual([
        "ra-draft-owner:https://a.example.com:dev-a",
        "ra-draft-owner:https://b.example.com:dev-b",
      ]);
    } finally {
      host.dispose();
    }
  });

  it("bounds AttachmentExecutor blobCache by entry count and total bytes with LRU eviction and re-read from store", async () => {
    const store = new MemoryAttachmentStore();
    store.seedBlob("r1", new Blob([new Uint8Array(10)]));
    store.seedBlob("r2", new Blob([new Uint8Array(10)]));
    store.seedBlob("r3", new Blob([new Uint8Array(10)]));
    // Simulate OPFS-backed store where peekMemoryBlob returns undefined after persisting.
    vi.spyOn(store, "peekMemoryBlob").mockReturnValue(undefined);
    const getSpy = vi.spyOn(store, "getLocalBlob");
    const exec = new AttachmentExecutor({
      store,
      onEvent: () => undefined,
      blobCacheMaxEntries: 2,
      blobCacheMaxBytes: 20,
    });

    await exec.ensureBlob("r1");
    await exec.ensureBlob("r2");
    expect(exec.cachedBlob("r1")?.size).toBe(10); // refresh r1 -> r2 becomes LRU
    await exec.ensureBlob("r3");

    expect(exec.cachedBlob("r2")).toBeUndefined();
    expect(exec.cachedBlob("r1")?.size).toBe(10);
    expect(exec.cachedBlob("r3")?.size).toBe(10);

    const reloaded = await exec.ensureBlob("r2");
    expect(reloaded?.size).toBe(10);
    expect(getSpy).toHaveBeenCalledTimes(4);
  });

  it("handleReleaseLocal on one ref does not abort unrelated in-flight handlePrepareImage or ensureBlob", async () => {
    const store = new MemoryAttachmentStore();
    const events: MediaEvent["event"][] = [];
    const prepStarted = deferred<void>();
    const releasePrep = deferred<void>();
    const readStarted = deferred<void>();
    const releaseRead = deferred<void>();
    const exec = new AttachmentExecutor({
      store,
      onEvent: (ev) => events.push(ev),
      prepareImage: async () => {
        prepStarted.resolve();
        await releasePrep.promise;
        return { bytes: new Uint8Array([0x89, 0x50, 0x4e, 0x47]), format: "png", width: 16, height: 16 };
      },
    });

    const refA = exec.stagePickedBlob(new Blob([new Uint8Array([1, 2])], { type: "image/png" }));
    const refB = exec.stagePickedBlob(new Blob([new Uint8Array([3, 4])], { type: "image/png" }));
    store.seedBlob("ref-c", new Blob([new Uint8Array([5, 6, 7])], { type: "image/png" }));
    const origPeek = store.peekMemoryBlob.bind(store);
    const origGet = store.getLocalBlob.bind(store);
    vi.spyOn(store, "peekMemoryBlob").mockImplementation((r) => (r === "ref-c" ? undefined : origPeek(r)));
    vi.spyOn(store, "getLocalBlob").mockImplementation(async (r) => {
      if (r === "ref-c") {
        readStarted.resolve();
        await releaseRead.promise;
      }
      return origGet(r);
    });

    const blobListeners = vi.fn();
    exec.subscribeBlobs(blobListeners);
    const epochBefore = exec.blobInvalidateEpoch;

    exec.handlePrepareImage(
      create(AttachmentPrepareImageEffectSchema, {
        opId: 301n,
        scope: SESSION_SCOPE,
        itemId: "img-b",
        sourceRef: refB,
        original: false,
        maxOriginalBytes: 20_971_520n,
        maxDimensionPx: 2048,
        maxCompressedBytes: 921_600n,
      }),
    );
    const ensureC = exec.ensureBlob("ref-c");
    await Promise.all([prepStarted.promise, readStarted.promise]);

    // Release unrelated refA while refB is transcoding and ref-c is loading.
    exec.handleReleaseLocal(create(AttachmentReleaseLocalEffectSchema, { refs: [refA] }));
    await Promise.resolve();
    await Promise.resolve();

    releasePrep.resolve();
    releaseRead.resolve();
    const [loadedC] = await Promise.all([ensureC, exec.whenIdle()]);

    expect(loadedC?.size).toBe(3);
    expect(exec.cachedBlob("ref-c")?.size).toBe(3);
    expect(exec.cachedBlob(refA)).toBeUndefined();
    expect(await store.getLocalBlob(refA)).toBeUndefined();
    expect(exec.blobInvalidateEpoch).toBeGreaterThan(epochBefore);
    expect(blobListeners).toHaveBeenCalled();

    const prepRes = events.find((e) => e.case === "attachmentPrepareImageResult" && e.value.opId === 301n);
    expect(prepRes?.case === "attachmentPrepareImageResult" && prepRes.value.ok).toBe(true);
    if (prepRes?.case === "attachmentPrepareImageResult") {
      expect(await store.getLocalBlob(prepRes.value.preparedRef)).toBeDefined();
      expect(await store.getLocalBlob(prepRes.value.thumbRef)).toBeDefined();
    }
  });

  it("LazyAttachmentStore adopts pre-load staged blobs into real WebAttachmentStore on write/list and awaits in-flight loading on deleteLocalRefs", async () => {
    const f = await storedSecurity();
    const prevKeyRange = globalThis.IDBKeyRange;
    vi.stubGlobal("IDBKeyRange", IDBKeyRange);
    const idb = indexedDB as unknown as IDBFactory;
    try {
      const rawFiles = new Map<string, Uint8Array>();
      const makeFileHandle = (name: string) => ({
        kind: "file" as const,
        name,
        async getFile() {
          const data = rawFiles.get(name);
          if (!data) {
            const err = new Error("missing");
            err.name = "NotFoundError";
            throw err;
          }
          return new File([data as Uint8Array<ArrayBuffer>], name);
        },
        async move(newName: string) {
          const prev = rawFiles.get(name);
          if (prev) {
            rawFiles.set(newName, prev);
            rawFiles.delete(name);
          }
        },
        async createWritable() {
          const chunks: Uint8Array[] = [];
          return {
            async write(chunk: Uint8Array | ArrayBuffer | Blob) {
              if (chunk instanceof Uint8Array) chunks.push(chunk.slice());
              else if (chunk instanceof ArrayBuffer) chunks.push(new Uint8Array(chunk.slice(0)));
              else chunks.push(new Uint8Array(await chunk.arrayBuffer()));
            },
            async close() {
              const total = chunks.reduce((s, c) => s + c.byteLength, 0);
              const out = new Uint8Array(total);
              let off = 0;
              for (const c of chunks) { out.set(c, off); off += c.byteLength; }
              rawFiles.set(name, out);
            },
            async abort() { chunks.length = 0; },
          };
        },
      });
      const blobsDir = {
        kind: "directory" as const,
        name: "blobs",
        async getFileHandle(name: string, opts?: { create?: boolean }) {
          if (!rawFiles.has(name)) {
            if (!opts?.create) {
              const err = new Error("missing");
              err.name = "NotFoundError";
              throw err;
            }
            rawFiles.set(name, new Uint8Array());
          }
          return makeFileHandle(name);
        },
        async removeEntry(name: string) { rawFiles.delete(name); },
        async *entries(): AsyncIterableIterator<[string, FileSystemHandle]> {
          for (const name of rawFiles.keys()) {
            yield [name, makeFileHandle(name) as unknown as FileSystemHandle];
          }
        },
      };
      const rootDir = {
        kind: "directory" as const,
        name: "",
        async getDirectoryHandle() {
          return {
            kind: "directory" as const,
            name: "remote-agent-attachments",
            async getDirectoryHandle() { return blobsDir; },
          };
        },
        async removeEntry() { rawFiles.clear(); },
      } as unknown as FileSystemDirectoryHandle;

      const acct = { server: "https://relay.example.com", deviceId: f.memberID };
      const backing = new WebAttachmentStore(acct, idb, async () => rootDir);
      const fakeRemote = { account: acct, attachmentStore: backing } as unknown as Remote;
      const lazy = new LazyAttachmentStore(() => fakeRemote);

      // Stage before loadReal() has ever been called.
      const payload = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 1, 2, 3, 4]);
      const stagedRef = lazy.stageBlob(new Blob([payload], { type: "image/png" }), { mimeType: "image/png" });
      expect(lazy.peekMemoryBlob(stagedRef)?.size).toBe(payload.byteLength);

      // list() must include the pre-load staged ref.
      const listed = await lazy.list();
      expect(listed.localRefs).toContain(stagedRef);

      // write() must persist the adopted staged blob into OPFS so a fresh WebAttachmentStore can decrypt it.
      await lazy.write(DraftStorageBucket.DRAFT, "session:s1", new Uint8Array([9, 8, 7]), [stagedRef]);
      const freshStore = new WebAttachmentStore(acct, idb, async () => rootDir);
      expect(await freshStore.probe()).toBe(true);
      const decrypted = await freshStore.getLocalBlob(stagedRef);
      expect(decrypted).toBeDefined();
      expect(new Uint8Array(await decrypted!.arrayBuffer())).toEqual(payload);

      // deleteLocalRefs while loadReal() is in-flight must await loading and delete from real store.
      const lazy2 = new LazyAttachmentStore(() => fakeRemote);
      const existingRef = await backing.putLocalBlob(new Uint8Array([42, 43]), { mimeType: "image/png" });
      const probePromise = lazy2.probe();
      const delPromise = lazy2.deleteLocalRefs([existingRef]);
      await Promise.all([probePromise, delPromise]);
      expect(await backing.getLocalBlob(existingRef)).toBeUndefined();
    } finally {
      vi.stubGlobal("IDBKeyRange", prevKeyRange);
    }
  });
});
