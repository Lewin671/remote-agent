import { create } from "@bufbuild/protobuf";
import * as l10n from "../i18n";
import type { Remote } from "../remote";
import {
  CLOCK_TICK_MS,
  INITIAL_ENTROPY_COUNT,
  localCalendar,
  scheduleLocalContext,
  timerKey,
} from "./host-routes";
import { buildEntropyProvided } from "./security-client";
import {
  EntropyProvidedSchema,
  EventSchema,
  LocaleChangedEventSchema,
  TimerFiredEventSchema,
  type Event,
  type LifecycleEvent,
  type ScheduleEvent,
  type TimerKind,
} from "../gen/remoteagent/core/v1/app_pb";

export interface HostLifecycleCallbacks {
  isClosed(): boolean;
  isStarted(): boolean;
  dispatchEvent(ev: Event): void;
  dispatchLifecycle(event: LifecycleEvent["event"]): void;
  dispatchSchedules(event: ScheduleEvent["event"]): void;
  clearMachinePollTimers(): void;
}

/**
 * Owns browser-side host lifecycle infrastructure: Core timer scheduling,
 * periodic local-calendar clock ticks, UI locale synchronization, initial
 * entropy/context bootstrap, and remote-attachment generation notifications.
 */
export class HostLifecycle {
  private readonly timers = new Map<string, { id: bigint; handle: ReturnType<typeof setTimeout> }>();
  private clockTimer?: ReturnType<typeof setInterval>;
  private unsubscribeLocaleFn?: () => void;
  private readonly remoteListeners = new Set<() => void>();
  private readonly detachedRemotes = new WeakSet<Remote>();
  private remoteGeneration = 0;

  constructor(
    private readonly callbacks: HostLifecycleCallbacks,
    private readonly calendarMonthHistory: number,
    private readonly calendarDayHistory: number,
  ) {}

  get remoteVersion(): number {
    return this.remoteGeneration;
  }

  get hasActiveTimers(): boolean {
    return this.timers.size > 0 || this.clockTimer !== undefined;
  }

  isRemoteDetached(remote: Remote): boolean {
    return this.detachedRemotes.has(remote);
  }

  markRemoteDetached(remote: Remote): void {
    this.detachedRemotes.add(remote);
  }

  subscribeRemote(fn: () => void): () => void {
    this.remoteListeners.add(fn);
    return () => { this.remoteListeners.delete(fn); };
  }

  notifyRemoteChanged(): void {
    this.remoteGeneration++;
    for (const fn of [...this.remoteListeners]) fn();
  }

  bootstrapInitialContext(): void {
    const initEntropy = buildEntropyProvided(INITIAL_ENTROPY_COUNT, INITIAL_ENTROPY_COUNT, 4096);
    this.callbacks.dispatchEvent(create(EventSchema, {
      domain: {
        case: "lifecycle",
        value: {
          event: {
            case: "clockUpdated",
            value: localCalendar(Date.now(), this.calendarMonthHistory, this.calendarDayHistory),
          },
        },
      },
      randomIds: initEntropy.randomIds,
      unitFloats: initEntropy.unitFloats,
    }));
    this.callbacks.dispatchLifecycle({
      case: "entropyProvided",
      value: create(EntropyProvidedSchema, { randomBytes: initEntropy.randomBytes }),
    });
    this.callbacks.dispatchSchedules({ case: "scheduleLocalContext", value: scheduleLocalContext() });
    this.callbacks.dispatchLifecycle({
      case: "localeChanged",
      value: create(LocaleChangedEventSchema, { uiLocale: l10n.localeStore.snapshot() }),
    });
    this.unsubscribeLocaleFn = l10n.localeStore.subscribe(() => {
      if (!this.callbacks.isClosed()) {
        this.callbacks.dispatchLifecycle({
          case: "localeChanged",
          value: create(LocaleChangedEventSchema, { uiLocale: l10n.localeStore.snapshot() }),
        });
      }
    });
  }

  emitClock(): void {
    const now = Date.now();
    this.callbacks.dispatchLifecycle({
      case: "clockUpdated",
      value: localCalendar(now, this.calendarMonthHistory, this.calendarDayHistory),
    });
    this.callbacks.dispatchSchedules({ case: "scheduleLocalContext", value: scheduleLocalContext(now) });
  }

  startClock(): void {
    clearInterval(this.clockTimer);
    this.clockTimer = setInterval(() => {
      if (!this.callbacks.isClosed() && this.callbacks.isStarted()) this.emitClock();
    }, CLOCK_TICK_MS);
    this.emitClock();
  }

  stopClock(): void {
    clearInterval(this.clockTimer);
    this.clockTimer = undefined;
  }

  scheduleTimer(timerId: bigint, kind: TimerKind, key: string, delayMs: bigint | number): void {
    const tk = timerKey(kind, key);
    const prev = this.timers.get(tk);
    if (prev) clearTimeout(prev.handle);
    const handle = setTimeout(() => {
      const cur = this.timers.get(tk);
      if (!cur || cur.id !== timerId) return;
      this.timers.delete(tk);
      if (!this.callbacks.isClosed()) {
        this.callbacks.dispatchLifecycle({
          case: "timerFired",
          value: create(TimerFiredEventSchema, { timerId, kind, key }),
        });
      }
    }, Math.max(0, Number(delayMs)));
    this.timers.set(tk, { id: timerId, handle });
  }

  cancelTimer(timerId: bigint, kind: TimerKind, key: string): void {
    const tk = timerKey(kind, key);
    const cur = this.timers.get(tk);
    if (cur && (timerId === 0n || cur.id === timerId)) {
      clearTimeout(cur.handle);
      this.timers.delete(tk);
    }
  }

  fireActiveTimer(kind: TimerKind, key = ""): boolean {
    const tk = timerKey(kind, key);
    const cur = this.timers.get(tk);
    if (!cur) return false;
    clearTimeout(cur.handle);
    this.timers.delete(tk);
    if (!this.callbacks.isClosed()) {
      this.callbacks.dispatchLifecycle({
        case: "timerFired",
        value: create(TimerFiredEventSchema, { timerId: cur.id, kind, key }),
      });
    }
    return true;
  }

  clearTimers(): void {
    for (const entry of this.timers.values()) clearTimeout(entry.handle);
    this.timers.clear();
    this.callbacks.clearMachinePollTimers();
  }

  unsubscribeLocale(): void {
    this.unsubscribeLocaleFn?.();
    this.unsubscribeLocaleFn = undefined;
  }

  dispose(): void {
    this.unsubscribeLocale();
    this.stopClock();
    this.clearTimers();
    this.remoteListeners.clear();
  }
}
