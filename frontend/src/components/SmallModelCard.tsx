import { useEffect, useState } from "react";
import type { DownloadJob, PilotSmallModel } from "../types";
import { api, errText, onEvent } from "../api";

// One-click Qwen3-VL, the small vision model that runs on this Mac. Used by
// the model library, first-run setup and Pilot settings. With forPilot it
// also becomes Pilot's click finder; elsewhere it is only downloaded and then
// shows in the model menu like any other model.
export default function SmallModelCard({ forPilot, inUse, onDone }: { forPilot?: boolean; inUse?: boolean; onDone?: (m: PilotSmallModel) => void }) {
  const [small, setSmall] = useState<PilotSmallModel | null>(null);
  const [job, setJob] = useState<DownloadJob | null>(null);
  const [err, setErr] = useState("");
  useEffect(() => {
    api.pilotSmallModelStatus().then(setSmall).catch(() => {});
  }, []);
  useEffect(() => {
    if (!job || job.status !== "downloading") return;
    return onEvent<DownloadJob>("library:job", (j) => {
      if (j.id !== job.id) return;
      setJob(j);
      if (j.status === "done")
        api
          .pilotSmallModelStatus()
          .then((s) => {
            setSmall(s);
            onDone?.(s);
          })
          .catch(() => {});
    });
  }, [job, onDone]);
  if (!small) return null;
  const get = async () => {
    setErr("");
    try {
      const id = await (forPilot ? api.installPilotSmallModel() : api.installSmallModel());
      setJob({ id, target: "lmstudio", name: small.name, done: 0, total: 0, status: "downloading" });
    } catch (e) {
      setErr(errText(e));
    }
  };
  const downloading = job?.status === "downloading";
  let body;
  if (forPilot ? inUse : small.installed) {
    body = <span className="small">{forPilot ? `Using ${small.name} on this Mac.` : `${small.name} is installed. Pick it in the model menu.`}</span>;
  } else if (downloading) {
    body = (
      <span className="small">
        Getting {small.name}
        {job.total > 0 ? `: ${Math.round((job.done / job.total) * 100)}%` : job.message ? `: ${job.message}` : "…"}
      </span>
    );
  } else {
    body = (
      <>
        <button type="button" className="secondary" onClick={get} disabled={!!small.problem}>
          {small.installed ? `Use ${small.name}` : `Get ${small.name} (about ${small.sizeGB} GB)`}
        </button>
        <span className="muted small">
          {small.problem ||
            (forPilot
              ? "A small vision model from Alibaba's Qwen team (Apache 2.0) that runs on this Mac. It finds things on screen and handles routine steps fast."
              : "A small, fast model from Alibaba's Qwen team (Apache 2.0) that reads images and runs well on any Mac. Good for quick chats and for Pilot.")}
        </span>
      </>
    );
  }
  return (
    <>
      <div className="row" style={{ alignItems: "center", gap: 12 }}>
        {body}
      </div>
      {(err || job?.status === "error") && <span className="error small">{err || job?.message}</span>}
    </>
  );
}
