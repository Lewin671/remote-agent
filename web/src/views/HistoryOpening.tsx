import { renderText } from "../core/text";
import { SessionOpeningStage } from "../gen/remoteagent/core/v1/session_view_pb";
import type { Text } from "../gen/remoteagent/core/v1/text_pb";
import { t } from "../i18n";
import { Banner, Skeleton } from "../ui";

/** Outside the scroller: neither placeholders nor notices enter the virtual
 * list's measurements or change a saved reading position. */
export function HistoryOpening({ stage, slowText, onRetry }: {
  stage?: SessionOpeningStage;
  slowText?: Text;
  onRetry?: () => void;
}) {
  if (stage === SessionOpeningStage.SLOW) {
    return <div className="history-opening">
      <div role="status"><Banner action={onRetry ? t("common.retry") : undefined} onAction={onRetry}>
        {renderText(slowText)}
      </Banner></div>
    </div>;
  }
  if (stage === SessionOpeningStage.PLACEHOLDER) {
    return <div className="history-opening">
      <div className="history-placeholder">
        <div className="me"><Skeleton lines={2} /></div>
        <div className="ai"><Skeleton lines={4} /></div>
      </div>
    </div>;
  }
  return null;
}
