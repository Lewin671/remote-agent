import { create, toBinary } from "@bufbuild/protobuf";
import { MemoryAttachmentStore } from "../attachment-store";
import { CoreHost } from "../core/host";
import {
  EventSchema as CoreEventSchema,
} from "../gen/remoteagent/core/v1/app_pb";
import {
  DemoMachineSchema,
  DemoSecuritySchema,
  DemoSessionSchema,
  SeedDemoWorldEventSchema,
} from "../gen/remoteagent/core/v1/security_pb";
import { MachineCapabilitiesSchema } from "../gen/remoteagent/v1/capabilities_pb";
import { Agent, ImageFormat, SessionStatus } from "../gen/remoteagent/v1/event_pb";
import { SessionSchema } from "../gen/remoteagent/v1/local_pb";
import { MachineMetaSchema } from "../gen/remoteagent/v1/remote_pb";
import { PEER_PROTOCOL_VERSION } from "../protocol";
import { Remote } from "../remote";
import { MemorySharedFileStore } from "../shared-file-store";

const DEMO_DEVICE = "demo-web";
const DEMO_MACHINE = "mac";
const DEMO_PROJECT = "/work/demo";

class SeedDemoRemote extends Remote {
  private readonly host: CoreHost;

  override readonly sharedFileStore = new MemorySharedFileStore();
  override readonly attachmentStore = new MemoryAttachmentStore();

  constructor(host: CoreHost) {
    super({ server: "https://demo.invalid", deviceId: DEMO_DEVICE, accountId: "demo-account" });
    this.host = host;
    host.attachRemote(this);
  }

  override securityConfig() {
    return undefined;
  }

  override start(): void {
    this.host.start();
  }

  override stop(): void {
    this.host.stop();
  }

  override setForeground(fg: boolean): void {
    this.host.setForeground(fg);
  }
}

/**
 * Seeds a CoreHost directly through Core's SeedDemoWorld event for `?demo` dev preview,
 * without pulling in the legacy DemoRemote test fixture.
 */
export function seedDemoApp(host: CoreHost, params: URLSearchParams): Remote {
  const remote = new SeedDemoRemote(host);
  const removed = params.get("conn") === "removed";
  const empty = params.get("empty");
  const nowMs = BigInt(Date.now());

  const machines =
    empty === "none"
      ? []
      : [
          create(DemoMachineSchema, {
            machineId: DEMO_MACHINE,
            online: empty !== "offline",
            rawMeta: toBinary(
              MachineMetaSchema,
              create(MachineMetaSchema, {
                hostname: "MacBook",
                home: "/Users/demo",
                protocolVersion: PEER_PROTOCOL_VERSION,
                projects: [{ path: DEMO_PROJECT }],
                capabilities: create(MachineCapabilitiesSchema, {
                  imageUpload: true,
                  maxImagesPerMessage: 4,
                  maxUploadBytes: 10n * 1024n * 1024n,
                  uploadFormats: [ImageFormat.PNG, ImageFormat.JPEG, ImageFormat.WEBP],
                  fileUpload: true,
                  maxFilesPerMessage: 4,
                  maxFileUploadBytes: 50n * 1024n * 1024n,
                  sharedFiles: true,
                  machineStatus: true,
                  scheduledTasks: true,
                  blobChunkBytes: 768 * 1024,
                }),
              }),
            ),
          }),
        ];

  const sessions =
    empty !== null
      ? []
      : [
          create(DemoSessionSchema, {
            sessionId: "s-demo",
            machineId: DEMO_MACHINE,
            lastSeq: 1n,
            updatedMs: nowMs,
            rawMeta: toBinary(
              SessionSchema,
              create(SessionSchema, {
                id: "s-demo",
                cwd: DEMO_PROJECT,
                agent: Agent.CODEX,
                status: SessionStatus.IDLE,
              }),
            ),
          }),
        ];

  const world = create(SeedDemoWorldEventSchema, {
    clearDirectReports: true,
    holdConnecting: removed ? true : undefined,
    replaceMachines: true,
    replaceSessions: true,
    replaceDevices: true,
    security: create(DemoSecuritySchema, {
      isMember: !removed,
      removed,
      selfDeviceId: DEMO_DEVICE,
      authorityDeviceId: DEMO_DEVICE,
      headEpoch: 1n,
      leaseEndMs: nowMs + 86_400_000n,
      trustedMachineIds: machines.map((m) => m.machineId),
      trustedClientIds: [DEMO_DEVICE],
    }),
    machines,
    sessions,
  });

  host.dispatch(create(CoreEventSchema, { domain: { case: "security", value: { event: { case: "seedDemoWorld", value: world } } } }));
  host.start();
  if (removed) {
    host.dispatch(create(CoreEventSchema, { domain: { case: "security", value: { event: { case: "seedDemoWorld", value: world } } } }));
  }

  return remote;
}
