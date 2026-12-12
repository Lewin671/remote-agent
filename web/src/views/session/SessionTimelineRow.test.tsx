import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";
import { TextSchema } from "../../gen/remoteagent/core/v1/text_pb";
import {
  SessionAgentMessageItemSchema,
  SessionInputStateItemSchema,
  SessionTimelineItemSchema,
  SessionToolCallItemSchema,
  SessionToolStatus,
} from "../../gen/remoteagent/core/v1/session_view_pb";
import { timelineRowPropsEqual, type TimelineRowProps } from "./SessionTimelineRow";

const noop = () => {};

function baseProps(item: TimelineRowProps["item"]): TimelineRowProps {
  return {
    item,
    sessionId: "s1",
    locale: "zh-CN",
    onExpandGroup: noop,
  };
}

describe("timelineRowPropsEqual", () => {
  it("treats freshly decoded identical agentMessage protos as equal", () => {
    const a = create(SessionTimelineItemSchema, {
      id: "m1",
      seq: 10n,
      endSeq: 10n,
      kind: { case: "agentMessage", value: create(SessionAgentMessageItemSchema, { markdown: "hello **world**" }) },
    });
    const b = create(SessionTimelineItemSchema, {
      id: "m1",
      seq: 10n,
      endSeq: 10n,
      kind: { case: "agentMessage", value: create(SessionAgentMessageItemSchema, { markdown: "hello **world**" }) },
    });
    const c = create(SessionTimelineItemSchema, {
      id: "m1",
      seq: 10n,
      endSeq: 10n,
      kind: { case: "agentMessage", value: create(SessionAgentMessageItemSchema, { markdown: "hello **updated**" }) },
    });
    expect(timelineRowPropsEqual(baseProps(a), baseProps(b))).toBe(true);
    expect(timelineRowPropsEqual(baseProps(a), baseProps(c))).toBe(false);
  });

  it("re-renders running toolCall rows when runningMetaText ticks", () => {
    const t1 = create(SessionTimelineItemSchema, {
      id: "tc1",
      seq: 20n,
      endSeq: 20n,
      kind: {
        case: "toolCall",
        value: create(SessionToolCallItemSchema, {
          callId: "c1",
          title: "go test",
          status: SessionToolStatus.RUNNING,
          runningMetaText: create(TextSchema, { literal: "0:05" }),
        }),
      },
    });
    const t2 = create(SessionTimelineItemSchema, {
      id: "tc1",
      seq: 20n,
      endSeq: 20n,
      kind: {
        case: "toolCall",
        value: create(SessionToolCallItemSchema, {
          callId: "c1",
          title: "go test",
          status: SessionToolStatus.RUNNING,
          runningMetaText: create(TextSchema, { literal: "0:06" }),
        }),
      },
    });
    expect(timelineRowPropsEqual(baseProps(t1), baseProps(t2))).toBe(false);
  });

  it("ignores unrelated outboxAttachments map identity changes for non-inputState rows", () => {
    const a = create(SessionTimelineItemSchema, {
      id: "m2",
      seq: 30n,
      endSeq: 30n,
      kind: { case: "agentMessage", value: create(SessionAgentMessageItemSchema, { markdown: "stable" }) },
    });
    const p1: TimelineRowProps = { ...baseProps(a), outboxAttachments: new Map() };
    const p2: TimelineRowProps = { ...baseProps(a), outboxAttachments: new Map() };
    expect(timelineRowPropsEqual(p1, p2)).toBe(true);

    const inputItem = create(SessionTimelineItemSchema, {
      id: "in1",
      seq: 31n,
      endSeq: 31n,
      kind: { case: "inputState", value: create(SessionInputStateItemSchema, { requestId: "r1" }) },
    });
    const m1 = new Map([["r1", []]]);
    const m2 = new Map([["r1", []]]);
    expect(timelineRowPropsEqual({ ...baseProps(inputItem), outboxAttachments: m1 }, { ...baseProps(inputItem), outboxAttachments: m2 })).toBe(false);
  });
});
