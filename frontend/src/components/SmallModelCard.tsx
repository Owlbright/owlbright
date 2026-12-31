import { useEffect, useState } from "react";
import type { DownloadJob, PilotSmallModel } from "../types";
import { api, errText, onEvent } from "../api";

// One-click Qwen3-VL, the small vision model that runs on this Mac. Used by
// first-run setup (starter: the big "set it up for me" block), the model
// library and Pilot settings. With forPilot it also becomes Pilot's click
// finder; elsewhere it is only downloaded and then shows in the model menu
// like any other model. When neither LM Studio nor Ollama is there, the same
// click installs LM Studio first.
export default function SmallModelCard({ forPilot, starter, inUse, onDone }: { forPilot?: boolean; starter?: boolean; inUse?: boolean; onDone?: (m: PilotSmallModel) => void }) {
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
  const progress = downloading ? (job.total > 0 ? `${Math.round((job.done / job.total) * 100)}%` : job.message || "Starting…") : "";
  const done = forPilot ? inUse : small.installed;
  const failed = err || (job?.status === "error" ? job.message : "");

  if (starter) {
    return (
      <div className="setup-starter">
        <div className="setup-starter-head">
          <strong>Recommended: {small.name}</strong>
          <span className="rec">Free</span>
        </div>
        <p className="small">
          A model is the AI that answers you. {small.name} is small (about {small.sizeGB} GB), runs on this Mac without internet, reads images and can use your apps with Pilot. You can add bigger
          models later.
        </p>
        {done ? (
          <p className="small ok-text">Ready. {small.name} is set up on this Mac.</p>
        ) : downloading ? (
          <p className="small">
            <span className="spinner" /> {small.needsEngine && !job.total ? progress : `Downloading ${small.name}: ${progress}`}
          </p>
        ) : (
          <>
            <button type="button" className="primary" onClick={get} disabled={!!small.problem}>
              Set it up for me
            </button>
            <p className="muted small">
              {small.problem ||
                (small.needsEngine
                  ? "This installs LM Studio, the free app that runs models on your Mac, then downloads the model. It takes a few minutes; you can keep using your Mac."
                  : "This downloads the model. It takes a few minutes; you can keep using your Mac.")}
            </p>
          </>
        )}
        {failed && <span className="error small">{failed}</span>}
      </div>
    );
  }

  let body;
  if (done) {
    body = <span className="small">{forPilot ? `Using ${small.name} on this Mac.` : `${small.name} is installed. Pick it in the model menu.`}</span>;
  } else if (downloading) {
    body = (
      <span className="small">
        Getting {small.name}: {progress}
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
          {small.needsEngine && !small.problem ? " Installs LM Studio (free) first." : ""}
        </span>
      </>
    );
  }
  return (
    <>
      <div className="row" style={{ alignItems: "center", gap: 12 }}>
        {body}
      </div>
      {failed && <span className="error small">{failed}</span>}
    </>
  );
}
