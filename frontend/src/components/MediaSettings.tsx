import { useState } from "react";
import { api } from "../api";

import { tx } from "../i18n";
interface Props {
  on: boolean;
  video: boolean; // this build offers video
  onChange: (on: boolean) => void;
}

// Image and video generation settings, shown at the top of the Tools tab.
export default function MediaSettings({ on, video, onChange }: Props) {
  const [log, setLog] = useState<string | null>(null);
  return (
    <div className="ep-card">
      <div className="row">
        <input type="checkbox" checked={on} onChange={(e) => onChange(e.target.checked)} />
        <b className="grow">{video ? tx("Image and video generation") : tx("Image generation")}<span className="badge" style={{ marginLeft: 8 }}>{tx("Built-in")}</span></b>
      </div>
      <p className="muted small">
        {video
          ? tx("Ask in chat to create an image, edit an image you attach, make a short video, or animate an image. Everything runs on this Mac through uv. Images use Z-Image Turbo and FLUX.2 Klein (mflux); videos use LTX-2.3 (ltx-2-mlx) and take several minutes. The chat model is unloaded while a video renders and loaded again after.")
          : tx("Ask in chat to create an image or edit an image you attach. Everything runs on this Mac through uv, with Z-Image Turbo and FLUX.2 Klein (mflux).")}
      </p>
      <p className="muted small">{tx("The first use of each kind downloads its model once: about 11 GB to create images, 17 GB to edit them")}{video ? tx(", and about 34 GB for video (26 GB video model plus an 8 GB text model)") : ""}{tx(". Downloads go to the Hugging Face cache in your home folder. Files are saved in the app's data folder under")}{" "}<span className="mono">{tx("media")}</span>{" "}{tx("and are not encrypted.")}</p>
      <div className="row gap0">
        <button className="link" onClick={async () => setLog(log !== null ? null : (await api.mediaLog()) || "(nothing generated yet)")}>
          {log !== null ? tx("Hide log") : tx("Last generation log")}
        </button>
      </div>
      {log !== null && <pre className="log">{log}</pre>}
    </div>
  );
}
