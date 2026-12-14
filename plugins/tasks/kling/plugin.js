export const meta = {
  apiVersion: 1,
  key: "kling",
  name: "Kling",
  icon: "Kling.Color",
  description: {
    en: "Kuaishou Kling video generation (text-to-video and image-to-video)",
    zh: "快手可灵视频生成（文生视频、图生视频）",
  },
  version: "1.2.2",
  author: { name: "QuantumNous" },
  channelTypes: [50],
  models: [
    "kling-v1",
    "kling-v1-6",
    "kling-v1-5",
    "kling-v2-master",
    "kling-v2-1",
    "kling-v2-1-master",
    "kling-v2-5-turbo",
    "kling-v2-6",
    "kling-video-o1",
    "kling-v3",
    "kling-v3-omni",
    "kling-4.0",
  ],
  fetchMode: "per_task",
  upstreams: ["vendor", "new_api"],
  usageSchema: {
    // Kling final unit deduction (estimated at submit, actual on completion).
    units: {
      type: "number",
      unit: "credit",
      description: { en: "Kling credit unit price", zh: "可灵资源包单位单价" },
    },
  },
  usageExamples: [
    { label: "v1 std 5s", facts: { units: 1 } },
    { label: "v1 pro 5s", facts: { units: 3.5 } },
    { label: "v2.5 turbo std 5s", facts: { units: 2 } },
    { label: "v2.6 pro 10s · audio", facts: { units: 10 } },
    { label: "v3 4k 5s", facts: { units: 15 } },
    { label: "4.0 1080p 10s", facts: { units: 15 } },
    { label: "4.0 1080p 10s · video input", facts: { units: 18 } },
    { label: "4.0 4k 10s", facts: { units: 35 } },
    { label: "4.0 4k HDR 10s", facts: { units: 40 } },
  ],
  protocols: [{ name: "openai_responses", supports: ["stream", "sync", "background"] }, "openai_video"],
  // Kling's own paths; the gateway also serves each under /kling.
  routes: [
    { method: "POST", path: "/v1/videos/text2video", type: "submit", action: "text_to_video", decode: "decodeSubmit", render: "taskCreated" },
    { method: "POST", path: "/v1/videos/image2video", type: "submit", action: "image_to_video", decode: "decodeSubmit", render: "taskCreated" },
    { method: "GET", path: "/v1/videos/text2video/:task_id", type: "query", render: "taskStatus" },
    { method: "GET", path: "/v1/videos/image2video/:task_id", type: "query", render: "taskStatus" },
    // Kling 4.0 takes the model in the path and answers its tasks at
    // GET /tasks?task_ids=.
    { method: "POST", path: "/text-to-video/kling-4.0", type: "submit", action: "text_to_video", decode: "kling4TextToVideo", render: "kling4Created" },
    { method: "POST", path: "/image-to-video/kling-4.0", type: "submit", action: "image_to_video", decode: "kling4ImageToVideo", render: "kling4Created" },
    { method: "POST", path: "/omni-video/kling-4.0", type: "submit", action: "reference_to_video", decode: "kling4OmniVideo", render: "kling4Created" },
    { method: "GET", path: "/tasks", type: "query", taskIdParam: "task_ids", render: "kling4Tasks" },
  ],
};

// Official resource-package unit consumption per output second, not a currency
// price (kling.ai/dev/pricing): silent, with native audio (sound "on"), and
// with a reference voice (voice_list). Covers every declared pre-4.0 model;
// unknown models fall back to a conservative upper-tier rate to prevent
// under-reservation, and Kling's final_unit_deduction settles the task.
const KLING_MODELS = {
  "kling-v1": { units: { std: 0.2, pro: 0.7 } },
  "kling-v1-5": { units: { std: 0.4, pro: 0.7 } },
  "kling-v1-6": { units: { std: 0.4, pro: 0.7 } },
  "kling-v2-master": { units: { pro: 2.0 } },
  "kling-v2-1": { units: { std: 0.4, pro: 0.7 } },
  "kling-v2-1-master": { units: { pro: 2.0 } },
  "kling-v2-5-turbo": { units: { std: 0.4, pro: 0.7 } },
  "kling-v2-6": { units: { std: 0.7, pro: 1.0 }, soundUnits: { pro: 1.0 }, voiceUnits: { pro: 1.2 } },
  "kling-video-o1": { units: { std: 0.7, pro: 1.5 } },
  "kling-v3": { units: { std: 0.7, pro: 1.5, "4k": 3.0 }, soundUnits: { std: 0.9, pro: 1.5, "4k": 3.0 } },
  "kling-v3-omni": { units: { std: 1.0, pro: 2.0 } },
};
const DEFAULT_KLING_MODEL = {
  units: { std: 1.0, pro: 2.0, "4k": 3.0 },
  soundUnits: { std: 1.0, pro: 2.0, "4k": 3.0 },
  voiceUnits: { std: 1.2, pro: 2.0, "4k": 3.0 },
};

// Kling 4.0 takes the model in the path and bills units per second of a total
// duration (kling.ai/document-api/pricing/base/video): the output alone, or,
// with an input video, twice the output, or input plus output when the input
// is longer. Input videos are feature_video, base_video and video character
// elements; Kling reports their length in usage.input_duration.
const KLING4_MODELS = ["kling-4.0"];
const KLING4_UNITS = { "720p": 1.0, "1080p": 1.5, "4k": 3.5 };
const KLING4_VIDEO_INPUT_UNITS = { "720p": 0.6, "1080p": 0.9, "4k": 2.1 };
const KLING4_HDR_ADDON_UNITS = { "1080p": 0.3, "4k": 0.5 };
// The shortest and the longest output in seconds; the longest is also the
// longest total of input videos.
const KLING4_MIN_SECONDS = 3;
const KLING4_MAX_SECONDS = 30;
// Whether an element is a video character is not in the request, so an
// element counts as an input video.
const KLING4_VIDEO_INPUTS = ["feature_video", "base_video", "element"];
const KLING4_ACTIONS = { "text-to-video": "text_to_video", "image-to-video": "image_to_video", "omni-video": "reference_to_video" };
// The text-to-video aspect ratios of kling-v2-5-turbo, kling-v2-6 and
// kling-v3, then of Kling 4.0. The host protocols send the one nearest the
// request's size; without a size Kling uses its default, 16:9.
const KLING_ASPECT_RATIOS = ["16:9", "9:16", "1:1"];
const KLING4_ASPECT_RATIOS = ["16:9", "9:16", "1:1", "21:9", "4:3", "3:4"];

// Kling's numeric error codes for the statuses the gateway answers with
// (kling.ai/document-api/api/get-started/error-codes).
const ERROR_CODES = { 400: 1201, 401: 1000, 403: 1103, 404: 1203, 429: 1302, 500: 5000, 503: 5001, 504: 5002 };

// Kling would call these back with its own task ids, which the gateway does
// not hand out, so a native request carrying them is refused.
const UNSUPPORTED_FIELDS = ["callback_url", "external_task_id"];

const P = utils.protocol;
const trimmed = P.trimmed;
const filePlaceholder = P.filePlaceholder;

// The host signal is authoritative on New API channels; the sk- key prefix
// stays as the heuristic for legacy type-50 channels pointed at a gateway.
function viaGateway(ctx) {
  return P.viaGateway(ctx, { skPrefix: true });
}

function tokenFor(ctx) {
  const apiKey = typeof (ctx && ctx.apiKey) === "string" ? ctx.apiKey.trim() : "";
  if (!apiKey) throw new Error("api_key is empty");
  if (viaGateway(ctx)) return apiKey;
  const parts = apiKey.split("|");
  if (parts.length === 1) return apiKey;
  const accessKey = parts.length === 2 ? parts[0].trim() : "";
  const secretKey = parts.length === 2 ? parts[1].trim() : "";
  if (!accessKey || !secretKey) throw new Error("invalid api_key, required format is accessKey|secretKey");
  const now = utils.unixNow();
  return utils.jwtSignHS256({ iss: accessKey, exp: now + 1800, nbf: now - 5 }, secretKey);
}

function pathFor(action) {
  return action === "image_to_video" ? "/v1/videos/image2video" : "/v1/videos/text2video";
}

function apiRoot(ctx) {
  return P.apiRoot(ctx, "/kling", { skPrefix: true });
}

function urlFor(ctx, action) {
  return apiRoot(ctx) + pathFor(action);
}

function requestHeaders(ctx) {
  return { Accept: "application/json", Authorization: "Bearer " + tokenFor(ctx), "User-Agent": "kling-sdk/1.0" };
}

// A host-protocol size, WIDTHxHEIGHT.
function sizeDimensions(size) {
  return P.parseSize(size, { errorMessage: "size must be WIDTHxHEIGHT, such as 1280x720" });
}

// The aspect ratio of the list nearest the size's.
function aspectRatio(dimensions, ratios) {
  return P.nearestAspectRatio(dimensions, ratios);
}

function submitModel(ctx, req) {
  return trimmed((ctx && ctx.upstreamModel) || (ctx && ctx.model) || (req && req.model) || "kling-v1");
}

function klingModel(model) {
  return Object.prototype.hasOwnProperty.call(KLING_MODELS, model) ? KLING_MODELS[model] : DEFAULT_KLING_MODEL;
}

function resolveKlingMode(model, mode) {
  const raw = trimmed(mode).toLowerCase();
  if (model === "kling-v2-master" || model === "kling-v2-1-master") {
    if (raw === "std") throw new Error(model + " does not support mode std");
    if (raw && raw !== "pro") throw new Error("mode must be pro");
    return "pro";
  }
  if (!raw) return "std";
  if (model === "kling-v3" && raw === "4k") return "4k";
  if (raw !== "std" && raw !== "pro") throw new Error(model === "kling-v3" ? "mode must be std, pro, or 4k" : "mode must be std or pro");
  return raw;
}

// Soft default for protocol metadata that 4.0 ignores; pre-4.0 submit still
// goes through resolveKlingMode so unsupported modes are refused.
function klingMode(mode) {
  return trimmed(mode).toLowerCase() || "std";
}

// Units per output second: native audio (sound "on", default "off") and a
// reference voice cost more. A mode the model's table does not list reserves
// the table's dearest, and audio the model has no table for the dearest audio
// of any model; the units Kling reports settle the task.
function unitsPerSecond(model, mode, metadata) {
  const profile = klingModel(model);
  let table = profile.units;
  if (trimmed(metadata && metadata.sound).toLowerCase() === "on") {
    const voice = Array.isArray(metadata && metadata.voice_list) && metadata.voice_list.length > 0;
    table = (voice && profile.voiceUnits) || profile.soundUnits || (voice ? DEFAULT_KLING_MODEL.voiceUnits : DEFAULT_KLING_MODEL.soundUnits);
  }
  if (Object.prototype.hasOwnProperty.call(table, mode)) return table[mode];
  return Object.keys(table).reduce((dearest, key) => Math.max(dearest, table[key]), 0);
}

// Kling takes duration as a string and checks it for the model; a duration is
// billed, so the plugin bounds it first.
function validateKlingDuration(value) {
  const n = typeof value === "string" && value.trim() !== "" ? Number(value) : value;
  if (!Number.isInteger(n) || n <= 0 || n > 3600) throw new Error("seconds must be a positive integer at most 3600");
  return n;
}

// Kling 4.0 makes 3 to 30 seconds, so another duration is refused before it is
// reserved.
function kling4Duration(value) {
  const n = typeof value === "string" && value.trim() !== "" ? Number(value) : value;
  if (!Number.isInteger(n) || n < KLING4_MIN_SECONDS || n > KLING4_MAX_SECONDS)
    throw new Error("duration must be an integer from " + KLING4_MIN_SECONDS + " to " + KLING4_MAX_SECONDS);
  return n;
}

// The duration Kling receives and the one billed: metadata.duration (the whole
// body on native routes) overrides the top-level duration, and Kling's default
// is 5.
function outboundDuration(req) {
  const metadata = (req && req.metadata) || {};
  let value = metadata.duration;
  if (value === undefined || value === null) value = req && req.duration;
  if (value === undefined || value === null) return 5;
  return validateKlingDuration(value);
}

function outboundMode(req, model) {
  const metadata = (req && req.metadata) || {};
  const topMode = trimmed(req && req.mode);
  const metaMode = trimmed(metadata.mode);
  if (topMode && metaMode && topMode.toLowerCase() !== metaMode.toLowerCase()) {
    throw new Error("mode and metadata.mode must match");
  }
  return resolveKlingMode(model, metaMode || topMode);
}

function hasKlingImage(req, hasInputReferenceFile) {
  if (hasInputReferenceFile) return true;
  const metadata = (req && req.metadata) || {};
  if (req && req.image && typeof req.image === "object" && !Array.isArray(req.image) && req.image.__fileRef) return true;
  return Boolean(trimmed(req && req.input_reference) || trimmed(req && req.image) || metadata.image || metadata.image_tail);
}

function plainObject(value) {
  return P.plainObject(value) || {};
}

function isKling4(model) {
  return KLING4_MODELS.includes(model);
}

// A native body goes to the API family of the route the client called; the
// host protocols pick it by model.
function usesKling4(ctx, req) {
  return req.vendorBody ? Boolean(req.endpoint) : isKling4(submitModel(ctx, req));
}

// 1080p is Kling 4.0's default; 4k (2160p) bills at the 4k tier, and any
// unlisted explicit resolution reserves the dearest tier conservatively.
function kling4Resolution(settings) {
  const raw = trimmed(settings.resolution).toLowerCase();
  if (!raw || raw === "1080p") return "1080p";
  if (raw === "720p") return "720p";
  if (raw === "4k" || raw === "2160p") return "4k";
  return "4k";
}

function kling4DynamicRange(settings) {
  const raw = trimmed(settings.dynamic_range).toLowerCase();
  if (raw === "hdr" || settings.hdr === true) return "hdr";
  return "sdr";
}

function kling4HdrAddon(resolution, dynamicRange) {
  if (dynamicRange !== "hdr") return 0;
  return Object.prototype.hasOwnProperty.call(KLING4_HDR_ADDON_UNITS, resolution) ? KLING4_HDR_ADDON_UNITS[resolution] : 0;
}

// Kling would call back, or look tasks up, by ids the gateway does not hand
// out. The duration is billed, so it is kept within Kling 4.0's range.
function checkKling4Body(body) {
  const options = plainObject(body.options);
  for (const name of UNSUPPORTED_FIELDS) {
    const value = options[name];
    if (value !== undefined && value !== null && value !== "") throw new Error("options." + name + " is not supported; query the task instead");
  }
  const settings = plainObject(body.settings);
  if (settings.duration !== undefined && settings.duration !== null) kling4Duration(settings.duration);
}

function checkPre4VendorBody(vendorBody, model) {
  if (!vendorBody || typeof vendorBody !== "object" || Array.isArray(vendorBody)) {
    throw new Error("request body must be an object");
  }
  for (const name of UNSUPPORTED_FIELDS) {
    const value = vendorBody[name];
    if (value !== undefined && value !== null && value !== "") {
      throw new Error(name + " is not supported; query the task instead");
    }
  }
  if (vendorBody.duration !== undefined && vendorBody.duration !== null) {
    validateKlingDuration(vendorBody.duration);
  }
  if (vendorBody.mode !== undefined && vendorBody.mode !== null && trimmed(vendorBody.mode) !== "") {
    resolveKlingMode(model, vendorBody.mode);
  }
}

// The Kling 4.0 request: a native body as the client wrote it, for the
// endpoint it called. The host protocols send text-to-video, or image-to-video
// with the first frame and an optional last frame; metadata adds Kling's own
// fields. Kling 4.0 has no mode, and without a duration Kling picks one.
function kling4Submission(ctx) {
  const req = ctx.requestBody || {};
  if (req.vendorBody) {
    if (typeof req.endpoint !== "string" || !Object.prototype.hasOwnProperty.call(KLING4_ACTIONS, req.endpoint)) {
      throw new Error("unsupported kling 4.0 endpoint");
    }
    if (typeof req.vendorBody !== "object" || Array.isArray(req.vendorBody)) {
      throw new Error("request body must be an object");
    }
    checkKling4Body(req.vendorBody);
    return { endpoint: req.endpoint, body: req.vendorBody };
  }
  const metadata = Object.assign({}, plainObject(req.metadata));
  const frames = [
    ["first_frame", req.image || metadata.image],
    ["last_frame", metadata.image_tail],
  ].filter(function (frame) {
    return frame[1];
  });
  let duration = metadata.duration;
  if (duration === undefined || duration === null) duration = req.duration;
  for (const name of ["mode", "duration", "image", "image_tail"]) delete metadata[name];
  const endpoint = frames.length ? "image-to-video" : "text-to-video";
  const settings = {};
  const size = trimmed(req.size);
  if (size) {
    const dimensions = sizeDimensions(size);
    // Kling 4.0 makes 720p, 1080p, and 4k; map size to the nearest tier by shorter side.
    settings.resolution = dimensions.shorter < 900 ? "720p" : dimensions.shorter >= 1800 ? "4k" : "1080p";
    if (endpoint === "text-to-video") settings.aspect_ratio = aspectRatio(dimensions, KLING4_ASPECT_RATIOS);
  }
  if (duration !== undefined && duration !== null) settings.duration = kling4Duration(duration);
  let body;
  if (endpoint === "text-to-video") body = req.prompt ? { prompt: req.prompt } : {};
  else {
    const contents = req.prompt ? [{ type: "prompt", text: req.prompt }] : [];
    for (const frame of frames) contents.push({ type: frame[0], url: filePlaceholder(frame[1]) });
    body = { contents: contents };
  }
  if (Object.keys(settings).length) body.settings = settings;
  Object.assign(body, metadata);
  checkKling4Body(body);
  return { endpoint: endpoint, body: body };
}

// Without a duration Kling follows the prompt or the base_video, so the
// longest output is reserved; only Kling knows the length of an input video,
// so the longest input is reserved. The units Kling reports settle the task.
function kling4ReservedUnits(body) {
  const settings = plainObject(body.settings);
  const resolution = kling4Resolution(settings);
  const dynamicRange = kling4DynamicRange(settings);
  const seconds = settings.duration === undefined || settings.duration === null ? KLING4_MAX_SECONDS : kling4Duration(settings.duration);
  const hdrAddon = kling4HdrAddon(resolution, dynamicRange) * seconds;
  const contents = Array.isArray(body.contents) ? body.contents : [];
  const videoInput = contents.some(function (item) {
    return item && KLING4_VIDEO_INPUTS.includes(item.type);
  });
  if (!videoInput) return KLING4_UNITS[resolution] * seconds + hdrAddon;
  return KLING4_VIDEO_INPUT_UNITS[resolution] * Math.max(seconds * 2, KLING4_MAX_SECONDS + seconds) + hdrAddon;
}

// The task's entry in a Kling 4.0 reply: the list GET /tasks answers, or the
// single task of the create reply.
function kling4Entry(reply, taskId) {
  const data = plainObject(reply).data;
  if (!Array.isArray(data)) return plainObject(data);
  if (!taskId && data.length === 1) return plainObject(data[0]);
  const matching = data.filter((entry) => entry && entry.id === taskId);
  return matching.length === 1 ? matching[0] : {};
}

// A Kling 4.0 reply carries the task as data, or as the only entry of the list
// GET /tasks answers; the earlier API's reply has data.task_id.
function isKling4Reply(reply) {
  const data = plainObject(reply).data;
  return Array.isArray(data) || Boolean(data && typeof data === "object" && data.id && !data.task_id);
}

function kling4Videos(entry) {
  return (Array.isArray(entry.outputs) ? entry.outputs : []).filter(function (output) {
    return output && output.type === "video";
  });
}

// Upstream durations are saturated before they become units.
function reportedSeconds(value) {
  const seconds = Number.parseFloat(value);
  return Number.isFinite(seconds) && seconds > 0 ? Math.min(seconds, 3600) : 0;
}

// The units Kling deducted from a resource package. Cash list_price is a
// vendor currency amount, not a credit unit, and must not be folded into the
// existing units settlement (and mixed cash+unit sums are not invented).
// Those paths fall back to the reported durations and the 4.0 vendor unit table.
function kling4DurationUnits(entry, ctx) {
  const videos = kling4Videos(entry);
  const output = reportedSeconds(videos.length ? videos[0].duration : "");
  if (!output) return null;
  const input = reportedSeconds(plainObject(entry.usage).input_duration);
  const state = plainObject(ctx && ctx.state);
  const resolution = kling4Resolution(state);
  const hdrAddon = kling4HdrAddon(resolution, kling4DynamicRange(state)) * output;
  if (!input) return { units: KLING4_UNITS[resolution] * output + hdrAddon };
  return { units: KLING4_VIDEO_INPUT_UNITS[resolution] * (input <= output ? output * 2 : input + output) + hdrAddon };
}

function kling4CompletedUnits(ctx, body) {
  const entry = kling4Entry(body, ctx && ctx.taskId);
  if (entry.status !== "succeeded") return null;
  const deductions = Array.isArray(entry.billing) ? entry.billing : [];
  const unitItems = [];
  let cashItems = 0;
  for (const item of deductions) {
    const type = item && item.charge_type;
    if (type === "unit") unitItems.push(item);
    else if (type === "cash") cashItems += 1;
  }
  if (unitItems.length && !cashItems) {
    const deducted = unitItems.reduce(function (sum, item) {
      const units = Number.parseFloat(item.amount);
      return units >= 0 ? sum + units : Number.NaN;
    }, 0);
    if (Number.isFinite(deducted) && deducted > 0) return { units: deducted };
  }
  return kling4DurationUnits(entry, ctx);
}

function decodeKling4Submit(endpoint) {
  return function (ctx) {
    if (!ctx.body || ctx.body.kind !== "json") throw new Error("JSON body required");
    const rawBody = P.plainObject(ctx.body.value);
    if (!rawBody) throw new Error("request body must be an object");
    const body = P.stripUnsafeKeys(rawBody);
    checkKling4Body(body);
    return { kind: "submit", model: "kling-4.0", requestBody: { model: "kling-4.0", vendorBody: body, endpoint: endpoint } };
  };
}

// Kling's own body, whose model_name is required, sent as is for Kling to
// check.
function decodeNativeSubmit(ctx) {
  if (!ctx.body || ctx.body.kind !== "json") throw new Error("JSON body required");
  const rawBody = P.plainObject(ctx.body.value);
  if (!rawBody) throw new Error("request body must be an object");
  const body = P.stripUnsafeKeys(rawBody);
  let model = typeof body.model_name === "string" ? body.model_name.trim() : "";
  if (!model) model = typeof body.model === "string" ? body.model.trim() : "";
  if (!model) throw new Error("model_name is required");
  for (const name of UNSUPPORTED_FIELDS) {
    if (body[name] !== undefined && body[name] !== null) throw new Error(name + " is not supported; query the task instead");
  }
  if (body.duration !== undefined && body.duration !== null) validateKlingDuration(body.duration);
  return { kind: "submit", model: model, requestBody: { model: model, vendorBody: body } };
}

export const native = {
  decodeSubmit: decodeNativeSubmit,
  taskCreated: function (ctx, task) {
    const result = task.data || {},
      data = result.data || {};
    return Object.assign({}, result, { data: Object.assign({}, data, { task_id: task.task_id }) });
  },
  // Kling's last reply for the task. The gateway can fail a task Kling still
  // reports as running (poll failures or the task timeout); it then reads failed.
  taskStatus: function (ctx, task) {
    const statusMap = { NOT_START: "submitted", SUBMITTED: "submitted", QUEUED: "submitted", IN_PROGRESS: "processing", SUCCESS: "succeed", FAILURE: "failed" };
    const result = task.data && typeof task.data === "object" && !Array.isArray(task.data) && !isKling4Reply(task.data) ? task.data : null;
    if (result) {
      const data = Object.assign({}, result.data && typeof result.data === "object" ? result.data : {}, { task_id: task.task_id });
      if (task.status === "FAILURE" && data.task_status !== "failed") {
        data.task_status = "failed";
        data.task_status_msg = task.fail_reason || "";
      }
      return Object.assign({}, result, { data: data });
    }
    return {
      code: 0,
      message: "",
      request_id: "",
      data: {
        task_id: task.task_id,
        task_status: statusMap[task.status] || "submitted",
        task_status_msg: task.fail_reason || "",
        created_at: task.created_at * 1000,
        updated_at: (task.updated_at || task.created_at) * 1000,
      },
    };
  },
  kling4TextToVideo: decodeKling4Submit("text-to-video"),
  kling4ImageToVideo: decodeKling4Submit("image-to-video"),
  kling4OmniVideo: decodeKling4Submit("omni-video"),
  kling4Created: function (ctx, task) {
    const result = plainObject(task.data);
    return Object.assign({}, result, { data: Object.assign({}, plainObject(result.data), { id: task.task_id }) });
  },
  // Kling 4.0 answers GET /tasks with a list; the gateway answers for one
  // task, from Kling's last reply. A task the gateway failed reads failed.
  kling4Tasks: function (ctx, task) {
    const statusMap = {
      NOT_START: "submitted",
      SUBMITTED: "submitted",
      QUEUED: "submitted",
      IN_PROGRESS: "processing",
      SUCCESS: "succeeded",
      FAILURE: "failed",
    };
    const result = isKling4Reply(task.data) ? plainObject(task.data) : {};
    const entry = Object.assign(
      { status: statusMap[task.status] || "submitted", create_time: task.created_at * 1000, update_time: (task.updated_at || task.created_at) * 1000 },
      kling4Entry(result, task.task_id),
      { id: task.task_id }
    );
    if (task.status === "FAILURE" && entry.status !== "failed") {
      entry.status = "failed";
      entry.message = task.fail_reason || "";
    }
    return Object.assign({ code: 0, message: "", request_id: "" }, result, { data: [entry] });
  },
  error: function (ctx, error) {
    return { code: ERROR_CODES[error.httpStatus] || (error.httpStatus >= 500 ? 5000 : 1200), message: error.message, request_id: error.requestId || "" };
  },
};

// Native routes send the client's own body with the channel's model. The host
// protocols add the prompt, first frame, mode and the aspect ratio nearest the
// size; image-to-video has no aspect ratio. They always send mode and
// duration, at Kling's defaults when absent.
export function buildSubmitRequest(ctx) {
  const req = ctx.requestBody;
  if (usesKling4(ctx, req)) {
    const model = submitModel(ctx, req);
    const submission = kling4Submission(ctx);
    return {
      url: apiRoot(ctx) + "/" + submission.endpoint + "/" + encodeURIComponent(model),
      method: "POST",
      headers: Object.assign({ "Content-Type": "application/json" }, requestHeaders(ctx)),
      body: submission.body,
      action: KLING4_ACTIONS[submission.endpoint],
    };
  }
  const metadata = P.stripUnsafeKeys(plainObject(req.metadata));
  const inferredAction = req.image || metadata.image || metadata.image_tail ? "image_to_video" : "text_to_video";
  const action = ctx.action === "text_to_video" || ctx.action === "image_to_video" ? ctx.action : inferredAction;
  const model = submitModel(ctx, req);
  if (!model) throw new Error("model_name is required");
  let body;
  if (req.vendorBody) {
    checkPre4VendorBody(req.vendorBody, model);
    body = Object.assign({}, req.vendorBody, { model_name: model });
  } else {
    body = {};
    if (req.prompt) body.prompt = req.prompt;
    if (req.image) body.image = req.image;
    if (req.mode) body.mode = req.mode;
    if (action === "text_to_video" && req.size !== undefined && req.size !== null && req.size !== "")
      body.aspect_ratio = aspectRatio(sizeDimensions(req.size), KLING_ASPECT_RATIOS);
    for (const key of UNSUPPORTED_FIELDS) {
      if (Object.prototype.hasOwnProperty.call(metadata, key)) throw new Error(key + " is not supported");
    }
    Object.assign(body, metadata);
    body.model_name = model;
    body.mode = outboundMode(req, model);
    body.duration = String(outboundDuration(req));
    if (body.image) body.image = filePlaceholder(body.image);
    if (body.image_tail) body.image_tail = filePlaceholder(body.image_tail);
    if (!body.prompt) delete body.prompt;
    if (!body.image) delete body.image;
  }
  return {
    url: urlFor(ctx, action),
    method: "POST",
    headers: Object.assign({ "Content-Type": "application/json" }, requestHeaders(ctx)),
    body: body,
    action: action,
  };
}

// A Kling 4.0 task keeps the resolution it was sent at, for a settlement
// without a unit deduction; the state also marks the task as one.
function isKling4Task(ctx) {
  return Boolean(plainObject(ctx && ctx.state).resolution);
}

export function parseSubmitResponse(ctx, resp) {
  const result = resp.body || {};
  if (result.code !== 0) throw new Error(result.message || "kling submit failed");
  const req = (ctx && ctx.requestBody) || {};
  if (usesKling4(ctx, req)) {
    if (!result.data || !result.data.id) throw new Error("missing task id");
    const settings = plainObject(kling4Submission(ctx).body.settings);
    return {
      taskId: result.data.id,
      taskData: result,
      state: { resolution: kling4Resolution(settings), dynamic_range: kling4DynamicRange(settings) },
    };
  }
  if (!result.data || !result.data.task_id) throw new Error("missing task_id");
  return { taskId: result.data.task_id, taskData: result };
}

export function extractUsage(ctx) {
  if (ctx.usagePurpose === "billing_ratios") return null;
  const req = ctx.requestBody || {};
  if (usesKling4(ctx, req)) return { units: kling4ReservedUnits(kling4Submission(ctx).body) };
  // A native body reads like the metadata of a host-protocol request.
  const model = submitModel(ctx, req);
  if (req.vendorBody) {
    checkPre4VendorBody(req.vendorBody, model);
  } else if (req.metadata) {
    for (const key of UNSUPPORTED_FIELDS) {
      if (Object.prototype.hasOwnProperty.call(req.metadata, key)) throw new Error(key + " is not supported");
    }
  }
  const source = req.vendorBody ? { metadata: req.vendorBody } : req;
  return { units: unitsPerSecond(model, outboundMode(source, model), source.metadata || {}) * outboundDuration(source) };
}

export function buildQueryRequest(ctx) {
  const taskId = encodeURIComponent(ctx.taskId);
  const url = isKling4Task(ctx) ? apiRoot(ctx) + "/tasks?task_ids=" + taskId : urlFor(ctx, ctx.action) + "/" + taskId;
  return { url: url, method: "GET", headers: requestHeaders(ctx) };
}

function klingVideoURL(video) {
  if (!video || typeof video !== "object") return "";
  return playableURL(video.url) || klingWatermarkVideoURL(video);
}

function playableURL(value) {
  return typeof value === "string" && /^https?:\/\/[^\s/?#@]+(?:[/?][^\s#]*)?$/i.test(value.trim()) ? value.trim() : "";
}

function klingWatermarkVideoURL(video) {
  if (!video || typeof video !== "object") return "";
  return playableURL(video.watermark_url) || playableURL(video.watermarked_url);
}

function parseKling4Result(ctx, body) {
  body = P.plainObject(body);
  if (!body) return { status: "UNKNOWN", reason: "invalid response body" };
  const entry = kling4Entry(body, ctx.taskId);
  const statuses = { submitted: "SUBMITTED", processing: "IN_PROGRESS", succeeded: "SUCCESS", failed: "FAILURE" };
  const status = statuses[entry.status];
  if (!status) return { status: "UNKNOWN", reason: "unknown task status: " + String(entry.status || "") };
  const result = { code: body.code || 0, taskId: entry.id, status: status, reason: entry.message || "" };
  const videos = status === "SUCCESS" ? kling4Videos(entry) : [];
  const videoURL = Array.isArray(videos) ? klingVideoURL(videos.find(klingVideoURL)) : "";
  if (status === "SUCCESS" && !videoURL) return { status: "FAILURE", reason: "video task succeeded without a video" };
  if (videoURL) result.url = videoURL;
  const usage = kling4CompletedUnits(ctx, body);
  if (usage && usage.units > 0) {
    result.completionTokens = Math.ceil(usage.units);
    result.totalTokens = Math.ceil(usage.units);
  }
  return result;
}

export function parseTaskResult(ctx, body) {
  if (isKling4Task(ctx)) return parseKling4Result(ctx, body);
  body = P.plainObject(body);
  if (!body) return { status: "UNKNOWN", reason: "invalid response body" };
  const data = plainObject(body.data);
  const statuses = { submitted: "SUBMITTED", processing: "IN_PROGRESS", succeed: "SUCCESS", failed: "FAILURE" };
  const status = statuses[data.task_status];
  if (!status) return { status: "UNKNOWN", reason: "unknown task status: " + String(data.task_status || "") };
  const videos = status === "SUCCESS" && data.task_result && data.task_result.videos ? data.task_result.videos : [];
  const result = { code: body.code || 0, taskId: data.task_id, status: status, reason: data.task_status_msg || "" };
  const videoURL = Array.isArray(videos) ? klingVideoURL(videos.find(klingVideoURL)) : "";
  if (status === "SUCCESS" && !videoURL) return { status: "FAILURE", reason: "video task succeeded without a video" };
  if (videoURL) result.url = videoURL;
  const units = Number.parseFloat(data.final_unit_deduction || "");
  if (Number.isFinite(units) && units > 0) {
    result.completionTokens = Math.ceil(units);
    result.totalTokens = Math.ceil(units);
  }
  return result;
}

function artifactVideo(ctx) {
  if (isKling4Task(ctx)) {
    const videos = kling4Videos(kling4Entry(P.extractArtifactData(ctx), ctx.upstreamTaskId || ctx.taskId));
    return videos.find(klingVideoURL) || null;
  }
  const result = (P.extractArtifactData(ctx).data || {}).task_result || {};
  const videos = Array.isArray(result.videos) ? result.videos : [];
  return videos.find(klingVideoURL) || null;
}

function artifactVideoURL(ctx) {
  return klingVideoURL(artifactVideo(ctx));
}

function artifactWatermarkVideoURL(ctx) {
  return klingWatermarkVideoURL(artifactVideo(ctx));
}

export function listArtifacts(task) {
  if (task.status !== "SUCCESS") return [];
  const artifacts = [];
  if (artifactVideoURL(task)) artifacts.push({ key: "video", type: "video" });
  if (artifactWatermarkVideoURL(task)) artifacts.push({ key: "video_watermark", type: "video" });
  return artifacts;
}

export function buildContentRequest(ctx) {
  let url = "";
  if (ctx.artifactKey === "video") url = artifactVideoURL(ctx);
  else if (ctx.artifactKey === "video_watermark") url = artifactWatermarkVideoURL(ctx);
  else throw new Error("artifact_not_found");
  if (!url) throw new Error("artifact_not_found");
  return { url: url, method: ctx.clientRequest.method, credentialless: true };
}

export function extractUsageOnComplete(ctx, _taskResult, body) {
  if (isKling4Task(ctx)) return kling4CompletedUnits(ctx, body);
  const data = (body && body.data) || {};
  if (
    !Object.prototype.hasOwnProperty.call(data, "final_unit_deduction") ||
    data.final_unit_deduction === undefined ||
    data.final_unit_deduction === null ||
    data.final_unit_deduction === ""
  ) {
    return null;
  }
  const units = Number.parseFloat(data.final_unit_deduction);
  if (!Number.isFinite(units) || units <= 0) return null;
  return { units: units };
}

export const protocols = {
  openai_responses: {
    decodeRequest: function (ctx) {
      if (!ctx.body || ctx.body.kind !== "json") throw new Error("JSON body required");
      const rawReq = P.plainObject(ctx.body.value);
      if (!rawReq) throw new Error("request body must be an object");
      const req = P.stripUnsafeKeys(rawReq);
      const model = trimmed(ctx.model);
      if (!model) throw new Error("model is required");
      if (req.images !== undefined && !Array.isArray(req.images)) throw new Error("images must be an array");
      if (req.metadata !== undefined && !P.plainObject(req.metadata)) throw new Error("metadata must be an object");
      const input = P.parseResponsesInput(req);
      const prompt = input.prompt || trimmed(req.prompt);
      const images = [];
      for (const image of [req.image, req.input_reference].concat(req.images || [], input.images)) {
        if (trimmed(image) && !images.includes(trimmed(image))) images.push(trimmed(image));
      }
      if (!prompt && images.length === 0) throw new Error("input is required");
      const metadata = Object.assign({}, plainObject(req.metadata));
      if (Object.prototype.hasOwnProperty.call(req, "mode")) metadata.mode = req.mode;
      metadata.mode = klingMode(metadata.mode);
      if (images.length > 1 && !metadata.image_tail) metadata.image_tail = images[1];
      const requestBody = { model: model, prompt: prompt, metadata: metadata };
      if (images.length) requestBody.image = images[0];
      if (Object.prototype.hasOwnProperty.call(req, "seconds")) requestBody.duration = req.seconds;
      else if (Object.prototype.hasOwnProperty.call(req, "duration")) requestBody.duration = req.duration;
      if (Object.prototype.hasOwnProperty.call(req, "size")) requestBody.size = req.size;
      return { kind: "submit", model: model, action: images.length ? "image_to_video" : "text_to_video", requestBody: requestBody };
    },
    renderEvents: function (ctx, task, previousState) {
      return P.renderProgressEvents(ctx, task, previousState, {});
    },
    renderFinal: function (ctx, _task) {
      return P.renderResponsesFinal(P.responsesVideoText(ctx), "kling");
    },
  },
  openai_video: {
    decodeRequest: function (ctx) {
      const parsed = P.parseMultipartBody(ctx.body, {
        allowedFileFields: ["input_reference"],
        maxFiles: 1,
        numberFields: ["seconds", "duration"],
      });
      const req = parsed.req;
      const hasInputReferenceFile = parsed.files.length > 0;
      const model = trimmed(ctx.model);
      if (!model) throw new Error("model is required");
      const seconds = req.seconds === undefined ? req.duration : req.seconds;
      // Without a duration the request builder sends Kling's default, 5, and
      // Kling 4.0 picks the length itself.
      if (seconds !== undefined) req.duration = validateKlingDuration(seconds);
      if (hasInputReferenceFile) {
        req.image = { __fileRef: "request_file:input_reference", encoding: "base64", maxBytes: 10485760 };
      } else {
        const image = trimmed(req.input_reference || req.image);
        if (image) req.image = image;
      }
      const metadata = plainObject(req.metadata);
      const effectiveModel = trimmed(ctx.upstreamModel) || model;
      req.mode = resolveKlingMode(effectiveModel, req.mode || metadata.mode);
      const hasImage = hasKlingImage(req, hasInputReferenceFile);
      // vendorBody/endpoint carry a native request's own body/path; clients of this protocol cannot set them.
      delete req.vendorBody;
      delete req.endpoint;
      return {
        kind: "submit",
        model: model,
        action: hasImage ? "image_to_video" : "text_to_video",
        requestBody: Object.assign({}, req, { model: model }),
      };
    },
    render: function (ctx, task) {
      const response = task.data || {};
      const data = response.data || {};
      const opts = { createdAt: data.created_at || 0 };
      if (isKling4Reply(response)) {
        const entry = kling4Entry(response);
        const videos = kling4Videos(entry);
        opts.createdAt = entry.create_time || 0;
        if (entry.update_time) opts.completedAt = entry.update_time;
        if (videos.length && videos[0].duration) opts.seconds = videos[0].duration;
        if (response.code !== 0 && response.message) opts.error = { message: response.message, code: String(response.code) };
        if (entry.status === "failed") opts.error = { message: entry.message || "", code: "" };
        return P.renderVideoFinal(task, opts);
      }
      if (data.updated_at) opts.completedAt = data.updated_at;
      const videos = data.task_result && data.task_result.videos ? data.task_result.videos : [];
      if (videos.length && videos[0].duration) opts.seconds = videos[0].duration;
      if (response.code !== 0 && response.message) opts.error = { message: response.message, code: String(response.code) };
      if (data.task_status === "failed") opts.error = { message: data.task_status_msg, code: "" };
      return P.renderVideoFinal(task, opts);
    },
  },
};
