import { useState } from "react";
import { routeForTask, useCoreHost, useScheduleSessionStripView, type Go } from "../../core/host";
import type { ScheduleSessionStripViewModel } from "../../gen/remoteagent/core/v1/schedules_view_pb";
import { t } from "../../i18n";
import { ChevronRight, Clock } from "../../icons";
import type { Remote } from "../../remote";
import { Sheet } from "../../ui";
import { str, unreadDot } from "./shared";

const LIST_CLS = "list";
const ACT_CLS = "act";

export function ScheduleStripView({ vm, onSelectTask }: { vm: ScheduleSessionStripViewModel; onSelectTask: (machineId: string, taskId: string) => void }) {
  const [choosing, setChoosing] = useState(false);
  if (!vm.visible || vm.tasks.length === 0) return null;
  return (
    <>
      <button className="schedule-strip" onClick={() => (vm.tasks.length === 1 ? onSelectTask(vm.tasks[0].machineId, vm.tasks[0].taskId) : setChoosing(true))}>
        <Clock /><span>{str(vm.summaryText)}</span><span className={ACT_CLS}>{t("schedule.manage")}<ChevronRight /></span>
      </button>
      {choosing && (
        <Sheet onClose={() => setChoosing(false)} title={t("schedule.this_conversation_s_scheduled_tasks")} action={{ label: t("common.cancel"), onClick: () => setChoosing(false) }}>
          <div className={LIST_CLS}>
            {vm.tasks.map((task) => (
              <button key={`${task.machineId}/${task.taskId}`} className="mi" onClick={() => { setChoosing(false); onSelectTask(task.machineId, task.taskId); }}>
                <div className="mt">{task.title}<div className="md">{[str(task.timingText), str(task.nextRunText)].filter(Boolean).join(" · ")}</div></div>
                {task.hasUnread && unreadDot(t("home.new_results"))}
                <ChevronRight className="chev" />
              </button>
            ))}
          </div>
        </Sheet>
      )}
    </>
  );
}

export function ScheduleStrip({ remote, sessionId, go }: { remote: Remote; sessionId: string; go: Go }) {
  const vm = useScheduleSessionStripView(useCoreHost(remote, go), sessionId);
  return <ScheduleStripView vm={vm} onSelectTask={(mid, tid) => go(routeForTask(mid, tid))} />;
}
