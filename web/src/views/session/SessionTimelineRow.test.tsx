import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";
import { TextSchema } from "../../gen/remoteagent/core/v1/text_pb";
import {
  SessionAgentMessageItemSchema,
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

  it("re-renders running toolCall rows when the time it has run ticks", () => {
    const t1 = create(SessionTimelineItemSchema, {
      id: "tc1",
      seq: 20n,
      endSeq: 20n,
      kind: {
        case: "toolCall",
        value: create(SessionToolCallItemSchema, {
          callId: "c1",
          line: create(TextSchema, { literal: "go test" }),
          status: SessionToolStatus.RUNNING,
          meta: create(TextSchema, { literal: "0:05" }),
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
          line: create(TextSchema, { literal: "go test" }),
          status: SessionToolStatus.RUNNING,
          meta: create(TextSchema, { literal: "0:06" }),
        }),
      },
    });
    expect(timelineRowPropsEqual(baseProps(t1), baseProps(t2))).toBe(false);
  });
});
