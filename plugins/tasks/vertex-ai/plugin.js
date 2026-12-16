// Gemini Omni bills tokens: input, text output (including thinking) and video
// output (with audio). A second of output video is reserved at these Vertex
// token densities (cloud.google.com/gemini-enterprise-agent-platform/generative-ai/pricing).
// These are vendor token estimates for reservation, not NewAPI USD price tables.
// Default ratio/price expressions for gemini-omni-* are left unset.
const OMNI_VIDEO_TOKENS_PER_SECOND = { "360p": 1931, "720p": 5792, "1080p": 8688, "4k": 17376 };
const RESOLUTIONS = Object.keys(OMNI_VIDEO_TOKENS_PER_SECOND);
const OMNI_TOKEN_LIMIT = 2147483647;
const OMNI_USAGE_SCHEMA = {
  // Input tokens (reported on completion).
  input_tokens: {
    type: "number",
    unit: "token",
    description: { en: "Input token unit price", zh: "输入 Token 单价" },
  },
  // Text output tokens, including thinking (reported on completion).
  output_tokens: {
    type: "number",
    unit: "token",
    description: { en: "Text output token unit price", zh: "文本输出 Token 单价" },
  },
  // Video output tokens (estimated at submit, reported on completion).
  video_tokens: {
    type: "number",
    unit: "token",
    description: { en: "Video output token unit price", zh: "视频输出 Token 单价" },
  },
};
function saturatedTokens(value) {
  if (value === undefined || value === null || typeof value === "boolean" || Array.isArray(value)) return NaN;
  if (typeof value === "string" && value.trim() === "") return NaN;
  const n = Number(value);
  if (!Number.isFinite(n) || n < 0) return NaN;
  return Math.min(n, OMNI_TOKEN_LIMIT);
}
// Input and text output are only known on completion, which reports them.
function omniUsageFacts(seconds, res) {
  return { input_tokens: 0, output_tokens: 0, video_tokens: saturatedTokens(seconds * OMNI_VIDEO_TOKENS_PER_SECOND[res]) };
}

export const meta = {
  apiVersion: 1,
  key: "vertex-ai",
  name: "Google Veo & Gemini Omni (Vertex AI)",
  icon: "VertexAI.Color",
  description: {
    en: "Google Veo and Gemini Omni Flash video generation on Vertex AI (text-to-video and image-to-video)",
    zh: "Google Veo 与 Gemini Omni Flash 视频生成（文生视频、图生视频），Vertex AI 版本",
  },
  version: "1.3.2",
  channelTypes: [41],
  author: { name: "QuantumNous" },
  models: [
    "veo-3.0-generate-001",
    "veo-3.0-fast-generate-001",
    "veo-3.1-generate-preview",
    "veo-3.1-fast-generate-preview",
    "gemini-omni-1.2-flash",
    "gemini-omni-1.1-flash-preview",
    "gemini-omni-flash-preview",
  ],
  fetchMode: "per_task",
  auth: { type: "oauth2_jwt" },
  upstreams: ["vendor", "new_api"],
  usageSchema: {
    // Requested video duration in seconds. Allowed values: 4, 6, 8.
    seconds: {
      type: "number",
      unit: "second",
      description: { en: "Video generation unit price", zh: "视频生成单价" },
    },
    // Requested video output resolution.
    resolution: {
      enum: ["720p", "1080p", "4k"],
      enumLabels: { "720p": { en: "720p", zh: "720p" }, "1080p": { en: "1080p", zh: "1080p" }, "4k": { en: "4k", zh: "4k" } },
      description: { en: "Output video resolution", zh: "输出视频分辨率" },
    },
    // Whether audio is generated. Default true. Audio and muted tiers have different prices.
    generate_audio: {
      type: "boolean",
      description: { en: "Whether audio is generated", zh: "是否生成音频" },
    },
  },
  usageExamples: [
    { label: "8s 720p audio", facts: { seconds: 8, resolution: "720p", generate_audio: true } },
    { label: "8s 720p muted", facts: { seconds: 8, resolution: "720p", generate_audio: false } },
    { label: "8s 1080p audio", facts: { seconds: 8, resolution: "1080p", generate_audio: true } },
    { label: "8s 4k audio", facts: { seconds: 8, resolution: "4k", generate_audio: true } },
  ],
  usageProfiles: [
    {
      models: ["gemini-omni-1.2-flash", "gemini-omni-1.1-flash-preview", "gemini-omni-flash-preview"],
      schema: OMNI_USAGE_SCHEMA,
      examples: [
        { label: "3s 360p", facts: omniUsageFacts(3, "360p") },
        { label: "8s 720p", facts: omniUsageFacts(8, "720p") },
        { label: "8s 1080p", facts: omniUsageFacts(8, "1080p") },
        { label: "10s 4k", facts: omniUsageFacts(10, "4k") },
      ],
    },
  ],
  // Vertex AI request and response bodies, for clients and for a downstream New
  // API gateway, at both API versions Vertex serves them (google-genai defaults
  // to v1beta1); the gateway also serves each under /vertex-ai. The model
  // segment carries the method: predictLongRunning submits and
  // fetchPredictOperation polls. The gateway runs every request in its own
  // channel's project; the operation names it returns echo the path's project
  // and location and end with the gateway task id.
  routes: [
    {
      method: "POST",
      path: "/v1/projects/:project/locations/:location/publishers/google/models/:model",
      type: "dynamic",
      decode: "modelMethod",
      render: "operation",
    },
    {
      method: "POST",
      path: "/v1beta1/projects/:project/locations/:location/publishers/google/models/:model",
      type: "dynamic",
      decode: "modelMethod",
      render: "operation",
    },
  ],
  protocols: [{ name: "openai_responses", supports: ["stream", "sync", "background"] }, "openai_video"],
};

const P = utils.protocol;
const trimmed = P.trimmed;
const plainObject = P.plainObject;

function safePathSegment(value, name) {
  const s = trimmed(value);
  if (!s || s === "." || s === ".." || !/^[A-Za-z0-9._-]+$/.test(s)) {
    throw new Error("invalid " + name + " path segment");
  }
  return encodeURIComponent(s);
}

function safeLocation(value) {
  const s = trimmed(value);
  if (!s || !/^[a-z0-9-]+$/i.test(s)) {
    throw new Error("invalid Vertex AI location");
  }
  return encodeURIComponent(s);
}

// On a New API channel the same plugin answers on another gateway, which
// serves the Vertex AI wire format under /vertex-ai, the form every gateway
// release serves, takes its own token as a Bearer header and runs the request
// in its own project.
const viaGateway = P.viaGateway;
function requestHeaders(ctx) {
  const headers = { "Content-Type": "application/json", Accept: "application/json", Authorization: ctx.authHeader };
  if (!viaGateway(ctx)) headers["x-goog-user-project"] = ctx.auth.projectId;
  return headers;
}

function omniModel(ctx) {
  return trimmed(ctx.upstreamModel || ctx.model).startsWith("gemini-omni-");
}
// Gemini Omni runs through the Interactions API, which Vertex serves on the
// global endpoint only, and returns the video inline in the interaction.
function interactionsURL(ctx, interactionId) {
  if (viaGateway(ctx)) throw new Error("Gemini Omni is not available through a New API gateway");
  const base = trimmed(ctx.baseUrl).replace(/\/$/, "") || "https://aiplatform.googleapis.com";
  const project = safePathSegment(ctx.auth && ctx.auth.projectId, "project");
  const url = base + "/v1beta1/projects/" + project + "/locations/global/interactions";
  return interactionId ? url + "/" + safePathSegment(interactionId, "interactionId") : url;
}
function omniResolution(req) {
  const metadata = req.metadata || {};
  const value = String(req.resolution || metadata.resolution || resolution(req.size)).toLowerCase();
  if (!RESOLUTIONS.includes(value)) throw new Error("resolution must be one of " + RESOLUTIONS.join(", "));
  return value;
}
// Omni 1.2 generates up to 15 seconds; 1.1 and first/last-frame interpolation
// stop at 10, which Vertex itself rejects.
function omniDuration(req) {
  const n = req.duration === undefined || req.duration === "" ? 8 : Number(req.duration);
  if (!Number.isInteger(n) || n < 3 || n > 15) throw new Error("seconds must be an integer from 3 to 15");
  return n;
}
// inputImage is an input image's media type and base64 bytes: an uploaded
// file placeholder, a data URL or bare base64.
function inputImage(ctx, image) {
  let mime = "";
  let data = image;
  if (plainObject(image) && image.__fileRef) {
    mime = String(image.mimeType || "").toLowerCase();
    if (mime !== "image/jpeg" && mime !== "image/png") {
      for (const file of ctx.files || []) {
        if (file.ref === image.__fileRef || file.field === "input_reference") {
          mime = String(file.mimeType || "").toLowerCase();
          break;
        }
      }
    }
  } else {
    const text = String(image);
    const comma = text.indexOf(",");
    data = text;
    if (text.startsWith("data:")) {
      mime = text.slice(5, comma).split(";")[0].toLowerCase();
      data = text.slice(comma + 1);
    } else if (text.startsWith("iVBORw0KGgo")) mime = "image/png";
    else if (text.startsWith("/9j/")) mime = "image/jpeg";
  }
  if (mime !== "image/jpeg" && mime !== "image/png") throw new Error("input image must be image/jpeg or image/png");
  return { mime: mime, data: data };
}
// Images keep the client's order: two are the first and last frame, more are
// subject references. The task hint limits the image count, so it is only sent
// for the single-image and text-only forms.
function omniSubmitRequest(ctx, req, model) {
  const input = [];
  const images = req.images || [];
  for (const image of images) {
    const frame = inputImage(ctx, image);
    input.push({ type: "image", mime_type: frame.mime, data: frame.data });
  }
  if (trimmed(req.prompt)) input.push({ type: "text", text: req.prompt });
  if (!input.length) throw new Error("prompt is required");
  const body = {
    model: model,
    input: input,
    response_format: [{ type: "video", aspect_ratio: aspect(req.size), resolution: omniResolution(req), duration: omniDuration(req) + "s" }],
    background: true,
    store: true,
  };
  const task = images.length ? "image_to_video" : "text_to_video";
  if (images.length < 2) body.generation_config = { video_config: { task: task } };
  return { url: interactionsURL(ctx), method: "POST", headers: requestHeaders(ctx), body: body, action: task };
}
function isInteraction(body) {
  return plainObject(body) !== null && (body.object === "interaction" || Array.isArray(body.steps));
}
// omniVideo locates the video of a finished interaction: the model_output
// step holds it inline (data) or at a Cloud Storage uri. Like an inline Veo
// video, the stored interaction keeps its media type only, so the path
// addresses the bytes for a download that fetches the interaction again.
function storageURI(value) {
  return typeof value === "string" && /^gs:\/\/[^\s/?#@]+\/[^\s?#]+$/.test(value.trim()) ? value.trim() : "";
}

function inlineVideo(value) {
  if (typeof value !== "string") return false;
  const text = value.trim();
  return text.length > 1 && text.length % 4 !== 1 && /^[A-Za-z0-9+/]+={0,2}$/.test(text);
}

function omniVideo(body, requirePayload = false, selection = null) {
  const steps = Array.isArray(body.steps) ? body.steps : [];
  for (let i = 0; i < steps.length; i++) {
    const step = steps[i];
    if (!plainObject(step) || step.type !== "model_output" || !Array.isArray(step.content)) continue;
    for (let j = 0; j < step.content.length; j++) {
      const part = step.content[j];
      if (!plainObject(part) || part.type !== "video") continue;
      if (selection && (selection.step !== i || selection.part !== j)) continue;
      if (requirePayload && !storageURI(part.uri) && !inlineVideo(part.data)) continue;
      return { path: ["steps", i, "content", j, "data"], mimeType: trimmed(part.mime_type) || "video/mp4", uri: storageURI(part.uri) };
    }
  }
  return null;
}
function omniTaskResult(body) {
  body = plainObject(body) || {};
  if (plainObject(body.error) && body.error.message) return { status: "FAILURE", progress: "100%", reason: body.error.message };
  const status = trimmed(body.status).toLowerCase();
  if (status === "in_progress" || status === "queued") return { status: "IN_PROGRESS", progress: "50%" };
  if (["failed", "cancelled", "canceled", "expired", "incomplete"].includes(status)) {
    const error = plainObject((body.errors || [])[0]) || {};
    const reason = [trimmed(error.code), trimmed(error.message)].filter(Boolean).join(": ");
    return { status: "FAILURE", progress: "100%", reason: reason || status };
  }
  if (status !== "completed") return { status: "UNKNOWN", reason: "unrecognized interaction state" };
  const video = omniVideo(body, true);
  if (!video) return { status: "FAILURE", progress: "100%", reason: "interaction completed without a video" };
  const result = { status: "SUCCESS", progress: "100%" };
  result.state = { step: video.path[1], part: video.path[3] };
  if (video.uri) result.remoteUrl = video.uri;
  return result;
}

function validImageInput(value) {
  value = trimmed(value);
  if (!value) return false;
  if (value.startsWith("data:")) {
    const comma = value.indexOf(",");
    return comma >= 0 && Boolean(value.slice(comma + 1));
  }
  return /^[A-Za-z0-9+/]+={0,2}$/.test(value);
}

function resolution(size) {
  const dims = P.parseSize(size);
  if (!dims) return "720p";
  return dims.longer >= 3840 ? "4k" : dims.longer >= 1920 ? "1080p" : "720p";
}
function aspect(size) {
  const dims = P.parseSize(size);
  return !dims ? "16:9" : dims.height > dims.width ? "9:16" : "16:9";
}
function assertSingleVideoCount(params) {
  for (const forbidden of ["duration_seconds", "sample_count", "number_of_videos", "generate_audio"]) {
    if (Object.prototype.hasOwnProperty.call(params, forbidden)) {
      throw new Error(forbidden + " is not supported");
    }
  }
  for (const key of ["sampleCount", "numberOfVideos"]) {
    if (params[key] !== undefined && params[key] !== null && params[key] !== "") {
      const count = typeof params[key] === "boolean" || Array.isArray(params[key]) ? Number.NaN : Number(params[key]);
      if (!Number.isInteger(count) || count !== 1) throw new Error(key + " must be 1");
    }
  }
}
function veoSeconds(value) {
  if (value === undefined || value === null || value === "") return 8;
  const n = typeof value === "boolean" || Array.isArray(value) ? Number.NaN : Number(value);
  if (n !== 4 && n !== 6 && n !== 8) throw new Error("seconds must be one of 4, 6, or 8");
  return n;
}
function duration(req) {
  const metadata = req.metadata || {};
  const raw = req.duration !== undefined && req.duration !== null && req.duration !== "" ? req.duration : metadata.durationSeconds;
  return veoSeconds(raw);
}
// The channel's region field, supporting both the structured channel settings
// and Vertex AI's plain/JSON-map channelOther format keyed by requested model.
function region(ctx, model) {
  const other = plainObject(ctx && ctx.channelOtherSettings) || {};
  const setting = plainObject(ctx && ctx.channelSetting) || {};
  const structured =
    other.vertex_region ||
    other.vertexRegion ||
    setting.vertex_region ||
    setting.vertexRegion ||
    other.api_version ||
    other.apiVersion ||
    setting.api_version ||
    setting.apiVersion;
  if (structured !== undefined && structured !== null && structured !== "") {
    if (typeof structured === "object") return trimmed(structured[model] || structured.default) || "global";
    return trimmed(structured) || "global";
  }
  const rawOther = trimmed(ctx && ctx.channelOther);
  if (rawOther.startsWith("{")) {
    try {
      const regions = JSON.parse(rawOther);
      if (plainObject(regions)) return trimmed(regions[model] || regions.default) || "global";
    } catch (e) {
      return rawOther;
    }
  }
  return rawOther || "global";
}
function apiBase(baseUrl, project, location) {
  const safeProj = safePathSegment(project, "project");
  const safeLoc = safeLocation(location);
  const base = String(baseUrl || "").replace(/\/$/, "");
  if (base) return base + (base.endsWith("/v1") ? "" : "/v1") + "/projects/" + safeProj + "/locations/" + safeLoc;
  return "https://" + (safeLoc === "global" ? "" : safeLoc + "-") + "aiplatform.googleapis.com/v1/projects/" + safeProj + "/locations/" + safeLoc;
}
function modelURL(ctx, project, location, model, action) {
  const safeModel = safePathSegment(model, "model");
  const safeAction = safePathSegment(action, "action");
  return apiBase(ctx.baseUrl + (viaGateway(ctx) ? "/vertex-ai" : ""), project, location) + "/publishers/google/models/" + safeModel + ":" + safeAction;
}
function decodeTaskId(value) {
  return utils.base64URLDecode(value);
}
function operationPart(name, marker) {
  const start = name.indexOf(marker);
  if (start < 0) return "";
  return name.slice(start + marker.length).split("/")[0];
}
// firstVideo is the first video of a finished operation: written to Cloud
// Storage (gcsUri) or returned inline (bytesBase64Encoded).
function firstVideo(operation) {
  return plainObject((((plainObject(operation) || {}).response || {}).videos || [])[0]) || {};
}
// fetchOperation reads a long-running operation by name, for the poller and
// for a video download.
function fetchOperation(ctx, name) {
  const project = operationPart(name, "projects/"),
    location = operationPart(name, "locations/"),
    model = operationPart(name, "models/");
  if (!project || !model) throw new Error("cannot extract project or model from operation name");
  return {
    url: modelURL(ctx, project, location || "us-central1", model, "fetchPredictOperation"),
    method: "POST",
    headers: requestHeaders(ctx),
    body: { operationName: name },
  };
}

export const native = {
  modelMethod: function (ctx) {
    const segment = String((ctx.params || {}).model || "");
    const separator = segment.lastIndexOf(":");
    const method = separator > 0 ? segment.slice(separator + 1) : "";
    if (!ctx.body || ctx.body.kind !== "json") throw new Error("JSON body required");
    const rawBody = plainObject(ctx.body.value);
    if (!rawBody) throw new Error("request body must be an object");
    const body = P.stripUnsafeKeys(rawBody);
    if (method === "fetchPredictOperation") {
      const name = String(body.operationName || "");
      const marker = name.lastIndexOf("/operations/");
      if (marker < 0) throw new Error("operationName must name an operation");
      return { kind: "query", taskIds: [name.slice(marker + "/operations/".length)] };
    }
    if (method !== "predictLongRunning") throw new Error("the path must name models/{model}:predictLongRunning or :fetchPredictOperation");
    const model = segment.slice(0, separator);
    const instances = Array.isArray(body.instances) ? body.instances : [];
    const instance = plainObject(instances[0]);
    if (instances.length !== 1 || !instance) throw new Error("instances must hold exactly one instance");
    // buildSubmitRequest sends only the prompt and the first frame.
    for (const key of Object.keys(instance)) {
      if (key !== "prompt" && key !== "image") throw new Error("instances[0]." + key + " is not supported");
    }
    const metadata = Object.assign({}, plainObject(body.parameters) || {});
    assertSingleVideoCount(metadata);
    delete metadata.numberOfVideos;
    metadata.sampleCount = 1;
    const requestBody = { model: model, prompt: instance.prompt, metadata: metadata };
    if (metadata.durationSeconds !== undefined) {
      requestBody.duration = metadata.durationSeconds;
      delete metadata.durationSeconds;
      if ([4, 6, 8].indexOf(Number(requestBody.duration)) < 0) throw new Error("durationSeconds must be one of 4, 6, or 8");
    }
    if (metadata.resolution !== undefined && ["720p", "1080p", "4k"].indexOf(String(metadata.resolution).toLowerCase()) < 0)
      throw new Error("resolution must be one of 720p, 1080p, or 4k");
    if (instance.image !== undefined) {
      const image = plainObject(instance.image) || {};
      const mime = trimmed(image.mimeType).toLowerCase();
      if (!trimmed(image.bytesBase64Encoded)) throw new Error("instances[0].image must carry bytesBase64Encoded");
      if (mime !== "image/jpeg" && mime !== "image/png") throw new Error("input image must be image/jpeg or image/png");
      requestBody.images = ["data:" + mime + ";base64," + image.bytesBase64Encoded];
    }
    return { kind: "submit", model: model, action: requestBody.images ? "image_to_video" : "text_to_video", requestBody: requestBody };
  },
  // Submission renders one task and fetchPredictOperation a list of one. The
  // poller can fail a task whose operation was still running; that operation
  // is rendered done with the failure.
  operation: function (ctx, tasks) {
    const task = Array.isArray(tasks) ? tasks[0] : tasks;
    const params = ctx.params || {};
    const data = plainObject(task.data) || {};
    const named = /\/models\/([^/]+)\/operations\//.exec(String(data.name || ""));
    const model = named ? named[1] : String(params.model || "").split(":")[0];
    const output = Object.assign({}, data, {
      name: "projects/" + params.project + "/locations/" + params.location + "/publishers/google/models/" + model + "/operations/" + task.task_id,
    });
    delete output.video_artifact;
    if (task.status === "SUCCESS" && ctx.artifacts && ctx.artifacts.video) output.video_artifact = true;
    if (task.status === "FAILURE" && !(plainObject(data.error) && data.error.message)) {
      output.done = true;
      output.error = { message: task.fail_reason || "task failed" };
      delete output.response;
    }
    return output;
  },
  error: function (ctx, error) {
    return { error: { code: error.httpStatus, message: error.message } };
  },
};

export function buildSubmitRequest(ctx) {
  if (ctx.authError) throw new Error(ctx.authError);
  const req = ctx.requestBody || {},
    metadata = Object.assign({}, req.metadata || {}),
    model = ctx.upstreamModel || "veo-3.0-generate-001";
  if (omniModel(ctx)) return omniSubmitRequest(ctx, req, model);
  assertSingleVideoCount(metadata);
  if (req.duration !== undefined && req.duration !== null && req.duration !== "") metadata.durationSeconds = veoSeconds(req.duration);
  else if (metadata.durationSeconds !== undefined && metadata.durationSeconds !== null && metadata.durationSeconds !== "")
    metadata.durationSeconds = veoSeconds(metadata.durationSeconds);
  if (!metadata.resolution && req.size) metadata.resolution = resolution(req.size);
  if (!metadata.aspectRatio && req.size) metadata.aspectRatio = aspect(req.size);
  if (metadata.resolution) metadata.resolution = String(metadata.resolution).toLowerCase();
  delete metadata.numberOfVideos;
  metadata.sampleCount = 1;
  const instance = { prompt: req.prompt };
  const image = (req.images || [])[0];
  if (image) {
    const frame = inputImage(ctx, image);
    instance.image = { bytesBase64Encoded: frame.data, mimeType: frame.mime };
  }
  return {
    // A gateway runs the request in its own project, so the path names none.
    url: modelURL(ctx, viaGateway(ctx) ? "-" : ctx.auth.projectId, region(ctx, ctx.model || model), model, "predictLongRunning"),
    method: "POST",
    headers: requestHeaders(ctx),
    body: { instances: [instance], parameters: metadata },
    action: image ? "image_to_video" : "text_to_video",
  };
}

export function parseSubmitResponse(ctx, resp) {
  const body = resp.body || {};
  if (omniModel(ctx)) {
    const id = trimmed(body.id);
    if (!id) throw new Error("missing interaction id");
    return { taskId: id, taskData: body };
  }
  if (!String(body.name || "").trim()) throw new Error("missing operation name");
  return { taskId: utils.base64URL(body.name), taskData: body };
}
export function extractUsage(ctx) {
  const req = ctx.requestBody || {};
  const metadata = req.metadata || {};
  if (omniModel(ctx)) return omniUsageFacts(omniDuration(req), omniResolution(req));
  assertSingleVideoCount(metadata);
  return {
    seconds: duration(req),
    resolution: String(metadata.resolution || resolution(req.size) || "720p").toLowerCase(),
    generate_audio: metadata.generateAudio !== false,
  };
}
// Facts Vertex does not report are omitted so the host keeps the submit estimate.
// Only gemini-omni-* uses this token schema; Veo keeps seconds/resolution/audio.
export function extractUsageOnComplete(ctx, _result, body) {
  if (!ctx || !omniModel(ctx)) return null;
  const usage = plainObject(body && body.usage);
  if (!usage) return null;
  const facts = {};
  const inputTokens = saturatedTokens(usage.total_input_tokens);
  if (Number.isFinite(inputTokens)) facts.input_tokens = inputTokens;
  let textTokens = saturatedTokens(usage.total_thought_tokens);
  let videoTokens = NaN;
  for (const item of Array.isArray(usage.output_tokens_by_modality) ? usage.output_tokens_by_modality : []) {
    const entry = plainObject(item) || {};
    const tokens = saturatedTokens(entry.tokens);
    const modality = trimmed(entry.modality).toLowerCase();
    if (!Number.isFinite(tokens)) continue;
    if (modality === "video" || modality === "audio") videoTokens = (Number.isFinite(videoTokens) ? videoTokens : 0) + tokens;
    else textTokens = (Number.isFinite(textTokens) ? textTokens : 0) + tokens;
  }
  if (Number.isFinite(textTokens)) facts.output_tokens = Math.min(textTokens, OMNI_TOKEN_LIMIT);
  if (Number.isFinite(videoTokens) && videoTokens > 0) facts.video_tokens = Math.min(videoTokens, OMNI_TOKEN_LIMIT);
  return facts;
}
export function buildQueryRequest(ctx) {
  if (omniModel(ctx)) return { url: interactionsURL(ctx, ctx.taskId), method: "GET", headers: requestHeaders(ctx) };
  return fetchOperation(ctx, decodeTaskId(ctx.taskId));
}
export function parseTaskResult(ctx, body) {
  if (omniModel(ctx)) return omniTaskResult(body);
  body = plainObject(body);
  if (!body) return { status: "UNKNOWN", reason: "unrecognized operation state" };
  if (body.error && body.error.message) return { status: "FAILURE", progress: "100%", reason: body.error.message };
  // Google long-running operations omit `done` (proto3 default) while still
  // running, so a missing key means in-progress; only a non-operation shape is
  // unrecognized.
  if (!String(body.name || "").trim()) return { status: "UNKNOWN", reason: "unrecognized operation state" };
  if (body.done !== true) return { status: "IN_PROGRESS", progress: "50%" };
  const result = { status: "SUCCESS", progress: "100%" };
  const video = firstVideo(body);
  const gcsUri = storageURI(video.gcsUri);
  // A gateway strips inline bytes and exposes the video by its task ID.
  if (!gcsUri && !inlineVideo(video.bytesBase64Encoded) && !(viaGateway(ctx) && body.video_artifact === true))
    return { status: "FAILURE", reason: "operation completed without a video" };
  if (gcsUri) result.remoteUrl = gcsUri;
  else result.state = { inline: true };
  return result;
}
// A video written to Cloud Storage stays there. An inline video is too large
// for the stored operation, which keeps its media type only, so a download
// fetches the operation again.
export function listArtifacts(task) {
  if (isInteraction(task && task.data)) {
    const omni = omniVideo(task.data, false, task.state);
    if (task.status !== "SUCCESS" || !omni || omni.uri) return [];
    return [{ key: "video", type: "video", mimeType: omni.mimeType }];
  }
  const video = firstVideo(task && task.data);
  if (task.status !== "SUCCESS" || storageURI(video.gcsUri)) return [];
  if (
    !(task.state && task.state.inline) &&
    !inlineVideo(video.bytesBase64Encoded) &&
    !/^video\//.test(typeof video.mimeType === "string" ? video.mimeType : "")
  )
    return [];
  return [{ key: "video", type: "video", mimeType: trimmed(video.mimeType) || "video/mp4" }];
}
export function buildContentRequest(ctx) {
  if (ctx.artifactKey !== "video") throw new Error("artifact_not_found");
  if (isInteraction(ctx && ctx.data)) {
    const omni = omniVideo(ctx.data, false, ctx.state);
    if (!omni) throw new Error("artifact_not_found");
    return {
      url: interactionsURL(ctx, ctx.upstreamTaskId),
      method: "GET",
      headers: requestHeaders(ctx),
      responseType: "json",
      contentPath: omni.path,
      mimeType: omni.mimeType,
    };
  }
  // Another gateway serves the video as the artifact of its task, the last
  // segment of the operation name.
  if (viaGateway(ctx)) {
    const taskID = decodeTaskId(ctx.upstreamTaskId).split("/").pop();
    return {
      url: ctx.baseUrl + "/v1/tasks/" + encodeURIComponent(taskID) + "/artifacts/video/content",
      method: ctx.clientRequest.method,
      headers: { Authorization: "Bearer " + ctx.apiKey },
    };
  }
  return Object.assign(fetchOperation(ctx, decodeTaskId(ctx.upstreamTaskId)), {
    responseType: "json",
    contentPath: ["response", "videos", 0, "bytesBase64Encoded"],
    mimeType: trimmed(firstVideo(ctx.data).mimeType) || "video/mp4",
  });
}
function remoteVideo(task) {
  if (!task || task.status !== "SUCCESS" || !task.data) return "";
  if (!isInteraction(task.data)) return storageURI(firstVideo(task.data).gcsUri);
  const video = omniVideo(task.data, true);
  return video ? video.uri : "";
}

function completionMessage(ctx, task) {
  const uri = remoteVideo(task);
  if (uri) return "Video saved to " + uri;
  const request = (ctx && ctx.requestBody) || {};
  const props = (task && task.properties) || {};
  const model = trimmed(request.model) || trimmed(props.origin_model_name) || "veo-3.0-generate-001";
  const isOmni = omniModel({ upstreamModel: (ctx && ctx.upstreamModel) || props.upstream_model_name, model: model }) || isInteraction(task && task.data);
  let seconds = 8;
  try {
    seconds = isOmni ? omniDuration(request) : duration(request);
  } catch {
    seconds = 8;
  }
  const status = String(task.status || "SUCCESS").toUpperCase();
  return (
    "Video generation for " + model + " completed (" + seconds + " seconds, status " + status + "). Retrieve the video through the native /v1/videos task flow."
  );
}

export const protocols = {
  openai_responses: {
    decodeRequest: function (ctx) {
      if (!ctx.body || ctx.body.kind !== "json") throw new Error("JSON body required");
      const rawReq = plainObject(ctx.body.value);
      if (!rawReq) throw new Error("request body must be an object");
      const req = P.stripUnsafeKeys(rawReq);
      const model = trimmed(ctx.model);
      if (!model) throw new Error("model is required");
      if (req.images !== undefined && !Array.isArray(req.images)) throw new Error("images must be an array");
      if (req.metadata !== undefined && !plainObject(req.metadata)) throw new Error("metadata must be an object");
      const input = P.parseResponsesInput(req);
      const prompt = input.prompt || trimmed(req.prompt);
      const images = [];
      for (const image of [req.image, req.input_reference].concat(req.images || [], input.images)) {
        if (trimmed(image) && !images.includes(trimmed(image))) images.push(trimmed(image));
      }
      if (!prompt && images.length === 0) throw new Error("input is required");
      if (!images.every(validImageInput)) throw new Error("input image must be a data URL or base64 value");
      const metadata = Object.assign({}, plainObject(req.metadata) || {});
      if (Object.prototype.hasOwnProperty.call(req, "resolution")) metadata.resolution = req.resolution;
      const isOmni = omniModel({ upstreamModel: ctx.upstreamModel, model: model });
      if (!isOmni) {
        assertSingleVideoCount(metadata);
        if (metadata.resolution !== undefined && metadata.resolution !== "") {
          const res = String(metadata.resolution).toLowerCase();
          if (res !== "720p" && res !== "1080p" && res !== "4k") throw new Error("resolution must be one of 720p, 1080p, or 4k");
          metadata.resolution = res;
        }
      }
      const requestBody = { model: model, prompt: prompt, metadata: metadata };
      if (images.length) requestBody.images = images;
      if (Object.prototype.hasOwnProperty.call(req, "seconds")) requestBody.duration = req.seconds;
      else if (Object.prototype.hasOwnProperty.call(req, "duration")) requestBody.duration = req.duration;
      if (!isOmni) {
        if (requestBody.duration !== undefined && requestBody.duration !== null && requestBody.duration !== "") {
          requestBody.duration = veoSeconds(requestBody.duration);
        } else if (metadata.durationSeconds !== undefined && metadata.durationSeconds !== null && metadata.durationSeconds !== "") {
          requestBody.duration = veoSeconds(metadata.durationSeconds);
          delete metadata.durationSeconds;
        }
      }
      if (Object.prototype.hasOwnProperty.call(req, "size")) requestBody.size = req.size;
      return { kind: "submit", model: model, action: images.length ? "image_to_video" : "text_to_video", requestBody: requestBody };
    },
    renderEvents: function (ctx, task, previousState) {
      return P.renderProgressEvents(ctx, task, previousState, { outputText: completionMessage });
    },
    renderFinal: function (ctx, task) {
      return P.renderResponsesFinal(completionMessage(ctx, task), { vendor: "vertex", artifact_mode: "native_videos" });
    },
  },
  openai_video: {
    decodeRequest: function (ctx) {
      const parsed = P.parseMultipartBody(ctx.body, {
        allowedFileFields: ["input_reference"],
        maxFiles: 1,
        allowedFileMimeTypes: ["image/jpeg", "image/png"],
        numberFields: ["seconds", "duration"],
      });
      const req = parsed.req;
      const hasInputReferenceFile = parsed.files.length > 0;
      const model = trimmed(ctx.model);
      if (!model) throw new Error("model is required");
      // Gemini Omni's duration and resolution are checked where the request is built.
      const omni = omniModel({ upstreamModel: ctx.upstreamModel, model: model });
      const seconds = req.seconds === undefined ? req.duration : req.seconds;
      if (seconds !== undefined) {
        const n = Number(seconds);
        if (!omni && n !== 4 && n !== 6 && n !== 8) throw new Error("seconds must be one of 4, 6, or 8");
        req.duration = n;
      }
      const providedResolution = req.resolution !== undefined ? req.resolution : req.metadata && req.metadata.resolution;
      if (!omni) {
        assertSingleVideoCount(plainObject(req.metadata) || {});
      }
      if (!omni && providedResolution !== undefined && providedResolution !== "") {
        const value = String(providedResolution).toLowerCase();
        if (value !== "720p" && value !== "1080p" && value !== "4k") throw new Error("resolution must be one of 720p, 1080p, or 4k");
      }
      if (req.resolution !== undefined && req.resolution !== "") {
        req.metadata = Object.assign({}, plainObject(req.metadata) || {}, { resolution: String(req.resolution).toLowerCase() });
      }
      if (hasInputReferenceFile) {
        req.images = [{ __fileRef: "request_file:input_reference", encoding: "base64", maxBytes: 20971520 }];
      } else {
        const image = trimmed(req.input_reference || req.image);
        if (image && (!Array.isArray(req.images) || req.images.length === 0)) req.images = [image];
      }
      return {
        kind: "submit",
        model: model,
        action: hasInputReferenceFile || (Array.isArray(req.images) && req.images.length > 0) ? "image_to_video" : "text_to_video",
        requestBody: Object.assign({}, req, { model: model }),
      };
    },
    render: function (ctx, task) {
      const opts = { useOriginModel: true, defaultModel: "veo-3.0-generate-001" };
      if (Number(task.updated_at) > 0) opts.completedAt = Number(task.updated_at);
      const output = P.renderVideoFinal(task, opts);
      const uri = remoteVideo(task);
      if (uri) output.video_url = uri;
      return output;
    },
  },
};
