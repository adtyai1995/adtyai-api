export const meta = {
  apiVersion: 1,
  key: "vidu",
  name: "Vidu",
  icon: "Vidu.Color",
  description: {
    en: "Shengshu Vidu video generation from text, images, keyframes or references",
    zh: "生数 Vidu 视频生成（文生视频、图生视频、首尾帧、参考生视频）",
  },
  version: "1.2.1",
  author: { name: "QuantumNous" },
  channelTypes: [52],
  models: [
    "viduq3-pro",
    "viduq3-turbo",
    "viduq3-pro-fast",
    "viduq3",
    "viduq3-mix",
    "viduq3-ad",
    "viduq3-drama",
    "viduq4-preview",
    "viduq2-pro",
    "viduq2-turbo",
    "viduq2-pro-fast",
    "viduq2",
    "viduq1-classic",
    "viduq1",
    "vidu2.0",
    "vidu1.5",
  ],
  fetchMode: "per_task",
  upstreams: ["vendor", "new_api"],
  usageSchema: {
    // estimated/actual Vidu credits
    credits: {
      type: "number",
      unit: "credit",
      description: { en: "Vidu credit unit price", zh: "Vidu 积分单价" },
    },
    // Requested video duration in seconds.
    duration: {
      type: "number",
      unit: "second",
      description: { en: "Video generation unit price", zh: "视频生成单价" },
    },
    // Requested output video resolution.
    resolution: {
      enum: ["360p", "540p", "720p", "1080p", "2K", "4K"],
      enumLabels: {
        "360p": { en: "360p", zh: "360p" },
        "540p": { en: "540p", zh: "540p" },
        "720p": { en: "720p", zh: "720p" },
        "1080p": { en: "1080p", zh: "1080p" },
        "2K": { en: "2K", zh: "2K" },
        "4K": { en: "4K", zh: "4K" },
      },
      description: { en: "Output video resolution", zh: "输出视频分辨率" },
    },
  },
  // credits is 0 in examples because this plugin does not estimate vendor credits;
  // schema completeness requires the key. Actual credits arrive from upstream.
  usageExamples: [
    { label: "q4 5s 4K", facts: { credits: 0, duration: 5, resolution: "4K" } },
    { label: "q3 pro 5s 1080p", facts: { credits: 0, duration: 5, resolution: "1080p" } },
    { label: "q2 5s 720p", facts: { credits: 0, duration: 5, resolution: "720p" } },
    { label: "q1 5s 1080p", facts: { credits: 0, duration: 5, resolution: "1080p" } },
    { label: "2.0 4s 360p", facts: { credits: 0, duration: 4, resolution: "360p" } },
    { label: "2.0 8s 720p", facts: { credits: 0, duration: 8, resolution: "720p" } },
  ],
  // Vidu request and response bodies, for clients and for a downstream New API
  // gateway, at Vidu's own paths; the gateway also serves each under /vidu.
  routes: [
    { method: "POST", path: "/ent/v2/text2video", type: "submit", decode: "createTask", render: "taskCreated" },
    { method: "POST", path: "/ent/v2/img2video", type: "submit", decode: "createTask", render: "taskCreated" },
    { method: "POST", path: "/ent/v2/start-end2video", type: "submit", decode: "createTask", render: "taskCreated" },
    { method: "POST", path: "/ent/v2/reference2video", type: "submit", decode: "createTask", render: "taskCreated" },
    { method: "GET", path: "/ent/v2/tasks/:task_id/creations", type: "query", render: "taskStatus" },
  ],
  protocols: [{ name: "openai_responses", supports: ["stream", "sync", "background"] }, "openai_video"],
};

// The models of each Vidu endpoint with their durations (shortest, longest,
// default) and resolutions, the default first, from
// platform.vidu.com/docs/api-reference/video-models; vidu2.0 from the pricing
// page, where 8 seconds come only in 720p. Vidu checks requests itself; the
// lists give the defaults it renders and the dearest a request can cost.
const Q4 = { durations: [3, 16, 5], resolutions: ["720p", "540p", "1080p", "2K", "4K"] };
const Q3 = { durations: [1, 16, 5], resolutions: ["720p", "540p", "1080p"] };
const Q3_FAST = { durations: [1, 16, 5], resolutions: ["720p", "1080p"] };
const Q3_REFERENCE = { durations: [3, 16, 5], resolutions: ["720p", "540p", "1080p"] };
const Q3_SCENE = { durations: [3, 15, 5], resolutions: ["720p", "1080p"] };
const Q2 = { durations: [1, 10, 5], resolutions: ["720p", "540p", "1080p"] };
const Q2_FRAMES = { durations: [1, 10, 5], resolutions: ["720p", "360p", "540p", "1080p"] };
const Q2_FAST = { durations: [1, 10, 5], resolutions: ["720p", "1080p"] };
const Q1 = { durations: [5, 5, 5], resolutions: ["1080p"] };
const VIDU2 = { durations: [4, 8, 4], resolutions: ["360p", "720p", "1080p"], longest: ["720p"] };
const VIDU1_5 = VIDU2;
const ENDPOINT_MODELS = {
  text_to_video: { "viduq3-pro": Q3, "viduq3-turbo": Q3, viduq2: Q2, viduq1: Q1, "vidu1.5": VIDU1_5 },
  image_to_video: {
    "viduq4-preview": Q4,
    "viduq3-pro": Q3,
    "viduq3-turbo": Q3,
    "viduq3-pro-fast": Q3_FAST,
    "viduq2-pro": Q2,
    "viduq2-turbo": Q2,
    "viduq1-classic": Q1,
    viduq1: Q1,
    "vidu2.0": VIDU2,
    "vidu1.5": VIDU1_5,
  },
  first_tail_to_video: {
    "viduq3-pro": Q3,
    "viduq3-turbo": Q3,
    "viduq3-pro-fast": Q3_FAST,
    "viduq2-pro": Q2_FRAMES,
    "viduq2-turbo": Q2_FRAMES,
    "viduq2-pro-fast": Q2_FAST,
    viduq1: Q1,
    "viduq1-classic": Q1,
    "vidu2.0": VIDU2,
    "vidu1.5": VIDU1_5,
  },
  reference_to_video: {
    "viduq4-preview": Q4,
    viduq3: Q3_REFERENCE,
    "viduq3-turbo": Q3_REFERENCE,
    "viduq3-mix": Q3_SCENE,
    "viduq3-ad": Q3_SCENE,
    "viduq3-drama": { durations: [2, 16, 8], resolutions: ["1080p", "720p"] },
    "viduq2-pro": Q2,
    viduq2: Q2,
    viduq1: Q1,
    "vidu2.0": { durations: [4, 4, 4], resolutions: ["360p", "720p"] },
    "vidu1.5": VIDU1_5,
  },
};
// Vidu's resolutions from the cheapest to the dearest.
const RESOLUTIONS = ["360p", "540p", "720p", "1080p", "2K", "4K"];
// The defaults of Vidu's current models with every resolution, for a
// host-protocol request whose model the endpoint does not list.
const WIDEST = { durations: [1, 16, 5], resolutions: ["720p", "360p", "540p", "1080p", "2K", "4K"] };

// The submit route names the action; one or two reference images would
// otherwise read as image-to-video or first-and-last-frame.
const ROUTE_ACTIONS = {
  text2video: "text_to_video",
  img2video: "image_to_video",
  "start-end2video": "first_tail_to_video",
  reference2video: "reference_to_video",
};

const ALLOWED_ACTIONS = ["text_to_video", "image_to_video", "first_tail_to_video", "reference_to_video"];

// The fields of Vidu's query reply (GET /ent/v2/tasks/{id}/creations); the
// create reply shares some of them under other names.
const QUERY_FIELDS = ["state", "err_code", "credits", "payload", "bgm", "off_peak", "creations"];

const P = utils.protocol;
const trimmed = P.trimmed;
const plainObject = P.plainObject;
const filePlaceholder = P.filePlaceholder;

// On a New API channel the same plugin answers on another gateway, which
// serves the Vidu wire format under /vidu, the form every gateway release
// serves, and takes its own token as a Bearer header.
const viaGateway = P.viaGateway;

function apiRoot(ctx) {
  return P.apiRoot(ctx, "/vidu", { suffix: "/ent/v2" });
}

function authorization(ctx) {
  return (viaGateway(ctx) ? "Bearer " : "Token ") + ctx.apiKey;
}

function isQ2Model(model) {
  return String(model || "").indexOf("viduq2") === 0;
}

function listedProfile(action, model) {
  const models = ENDPOINT_MODELS[action] || {};
  return Object.prototype.hasOwnProperty.call(models, model) ? models[model] : null;
}

// The longest duration and dearest resolution of a model on an endpoint. A
// model listed only on other endpoints takes those of all of them, and a
// model the plugin does not list those of every Vidu model.
function dearestSettings(action, model) {
  let profiles = [listedProfile(action, model)];
  if (!profiles[0])
    profiles = Object.keys(ENDPOINT_MODELS)
      .map((name) => listedProfile(name, model))
      .filter(Boolean);
  if (!profiles.length) {
    for (const name of Object.keys(ENDPOINT_MODELS)) profiles = profiles.concat(Object.keys(ENDPOINT_MODELS[name]).map((key) => ENDPOINT_MODELS[name][key]));
  }
  const settings = { duration: 0, resolution: RESOLUTIONS[0] };
  for (const profile of profiles) {
    settings.duration = Math.max(settings.duration, profile.durations[1]);
    for (const tier of profile.resolutions) {
      if (RESOLUTIONS.indexOf(tier) > RESOLUTIONS.indexOf(settings.resolution)) settings.resolution = tier;
    }
  }
  return settings;
}

// The duration and resolution a native request is reserved for: those the
// plugin can read from the body, the model's defaults on the endpoint when
// the body leaves them out, and otherwise the dearest the model renders.
function nativeSettings(action, model, body) {
  const listed = listedProfile(action, model);
  const settings = dearestSettings(action, model);
  const seconds = typeof body.duration === "number" || typeof body.duration === "string" ? Number(body.duration) : NaN;
  let durationKnown = true;
  if (Number.isInteger(seconds) && seconds > 0 && seconds <= 3600) settings.duration = seconds;
  else if ((body.duration === undefined || body.duration === null) && listed) settings.duration = listed.durations[2];
  else durationKnown = false;
  const tier = RESOLUTIONS.find((item) => item.toLowerCase() === trimmed(body.resolution).toLowerCase());
  if (tier) settings.resolution = tier;
  else if ((body.resolution === undefined || body.resolution === null) && listed && durationKnown)
    settings.resolution = listed.longest && settings.duration === listed.durations[1] ? listed.longest[0] : listed.resolutions[0];
  return settings;
}

// The host protocols map an OpenAI size or a tier in any case onto the
// model's resolutions; an unknown value keeps the model's default.
function mappedResolution(value, resolutions) {
  const raw = trimmed(value);
  if (!raw) return undefined;
  const tier = resolutions.find((item) => item.toLowerCase() === raw.toLowerCase());
  if (tier) return tier;
  const parts = raw.toLowerCase().replace("*", "x").split("x");
  const width = Number(parts[0]);
  const height = Number(parts[1]);
  if (parts.length !== 2 || !(width > 0) || !(height > 0)) return undefined;
  const longer = Math.max(width, height);
  const wanted = longer >= 3840 ? "4K" : longer >= 2560 ? "2K" : longer >= 1920 ? "1080p" : longer >= 1280 ? "720p" : longer >= 960 ? "540p" : "360p";
  return resolutions.includes(wanted) ? wanted : undefined;
}

// The duration and resolution a host-protocol or legacy request sends Vidu:
// the request's, whose size or resolution may sit in metadata, or the model's
// defaults on the endpoint. Vidu checks them for the model.
function requestSettings(req, action, model) {
  const profile = listedProfile(action, model) || WIDEST;
  const duration = req.duration === undefined || req.duration === null || req.duration === "" ? profile.durations[2] : Number(req.duration);
  if (!Number.isInteger(duration) || duration <= 0 || duration > 3600) throw new Error("seconds must be between 1 and 3600");
  const resolutions = profile.longest && duration === profile.durations[1] ? profile.longest : profile.resolutions;
  const metadata = (req && req.metadata) || {};
  return { duration: duration, resolution: mappedResolution(req.resolution || metadata.resolution || req.size, resolutions) || resolutions[0] };
}

function viduImages(req) {
  if (Array.isArray(req && req.images) && req.images.length) return req.images;
  const metadata = plainObject(req && req.metadata);
  if (metadata && Array.isArray(metadata.images) && metadata.images.length) return metadata.images;
  return [];
}

function actionFor(req) {
  if (req && req.vendorBody) {
    const nativeAction = trimmed(req.action);
    if (ALLOWED_ACTIONS.indexOf(nativeAction) < 0) throw new Error("unsupported vidu action: " + nativeAction);
    return nativeAction;
  }
  const explicit = trimmed(req && req.action);
  if (explicit) {
    if (ALLOWED_ACTIONS.indexOf(explicit) < 0) throw new Error("unsupported vidu action: " + explicit);
    return explicit;
  }
  const images = viduImages(req);
  if (images.length === 0) return "text_to_video";
  if (images.length === 2) return "first_tail_to_video";
  if (images.length > 2) return "reference_to_video";
  return "image_to_video";
}

function resolvedModel(ctx, req) {
  const action = actionFor(req);
  let model = trimmed((ctx && ctx.upstreamModel) || (ctx && ctx.model) || (req && req.model)) || "viduq1";
  if (!(req && req.vendorBody) && action === "reference_to_video" && isQ2Model(model)) model = "viduq2";
  return model;
}

function pathFor(action) {
  if (action === "image_to_video") return "/img2video";
  if (action === "first_tail_to_video") return "/start-end2video";
  if (action === "reference_to_video") return "/reference2video";
  return "/text2video";
}

export const native = {
  // Vidu's own body, sent as is for Vidu to check. The route names the
  // endpoint.
  createTask: function (ctx) {
    if (!ctx.body || ctx.body.kind !== "json") throw new Error("JSON body required");
    const rawBody = plainObject(ctx.body.value);
    if (!rawBody) throw new Error("request body must be an object");
    const body = P.stripUnsafeKeys(rawBody);
    const model = trimmed(body.model);
    if (!model) throw new Error("model is required");
    if (body.callback_url !== undefined && body.callback_url !== null) throw new Error("callback_url is not supported; query the task instead");
    const action = ROUTE_ACTIONS[ctx.path.slice(ctx.path.lastIndexOf("/") + 1)];
    if (!action) throw new Error("unsupported vidu route");
    return { kind: "submit", model: model, action: action, requestBody: { model: model, action: action, vendorBody: body } };
  },
  taskCreated: function (ctx, task) {
    return Object.assign({}, plainObject(task.data) || {}, { task_id: task.task_id });
  },
  // Vidu's query reply. Before the first poll the task holds the create
  // reply, whose query fields are kept; the poller can fail a task whose
  // snapshot was still processing, which then reads failed so a downstream
  // gateway sees the same state.
  taskStatus: function (ctx, task) {
    const data = plainObject(task.data) || {};
    let output = Object.assign({}, data, { id: task.task_id });
    if (data.task_id !== undefined && data.id === undefined) {
      output = { id: task.task_id, err_code: "", creations: [] };
      for (const key of QUERY_FIELDS) {
        if (data[key] !== undefined) output[key] = data[key];
      }
    }
    if (task.status === "FAILURE" && output.state !== "failed") {
      output.state = "failed";
      output.err_code = output.err_code || task.fail_reason || "task failed";
    }
    return output;
  },
  error: function (ctx, error) {
    return { code: error.code, message: error.message };
  },
};

// The duration and resolution the task is reserved for, for the model the
// channel sends.
function submitSettings(ctx, action) {
  const req = plainObject(ctx && ctx.requestBody) || {};
  const model = resolvedModel(ctx, req);
  return req.vendorBody ? nativeSettings(action, model, plainObject(req.vendorBody) || {}) : requestSettings(req, action, model);
}

// A native request reaches Vidu as the client sent it. The host protocols
// put the prompt and images in Vidu's fields and their other Vidu fields in
// metadata, which cannot replace the billed model, duration and resolution.
export function buildSubmitRequest(ctx) {
  const req = P.stripUnsafeKeys(plainObject(ctx.requestBody) || {});
  const action = actionFor(req);
  const model = resolvedModel(ctx, req);
  let body;
  if (req.vendorBody) {
    const vendorBody = P.stripUnsafeKeys(plainObject(req.vendorBody) || {});
    if (vendorBody.callback_url !== undefined && vendorBody.callback_url !== null) {
      throw new Error("callback_url is not supported; query the task instead");
    }
    body = Object.assign({}, vendorBody, { model: model });
  } else {
    const metadata = P.stripUnsafeKeys(plainObject(req.metadata) || {});
    delete metadata.action;
    const settings = requestSettings(req, action, model);
    body = Object.assign({}, metadata, { model: model }, settings);
    if (trimmed(req.prompt)) body.prompt = req.prompt;
    const resolvedImages = viduImages(req);
    if (resolvedImages.length) body.images = resolvedImages;
    delete body.action;
  }
  if (Array.isArray(body.images)) body.images = body.images.map(filePlaceholder);
  return {
    url: apiRoot(ctx) + pathFor(action),
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "application/json", Authorization: authorization(ctx) },
    body: body,
    action: action,
  };
}

export function parseSubmitResponse(ctx, resp) {
  if (!resp.body || resp.body.state === "failed") throw new Error("task failed");
  if (!resp.body.task_id) throw new Error("missing task_id");
  return { taskId: resp.body.task_id, taskData: resp.body };
}

export function extractUsage(ctx) {
  if (ctx.usagePurpose === "billing_ratios") return null;
  const req = plainObject(ctx.requestBody) || {};
  return submitSettings(ctx, actionFor(req));
}

export function buildQueryRequest(ctx) {
  return {
    url: apiRoot(ctx) + "/tasks/" + encodeURIComponent(ctx.taskId) + "/creations",
    method: "GET",
    headers: { Accept: "application/json", Authorization: authorization(ctx) },
  };
}

function creationVideoURL(creations) {
  for (const creation of Array.isArray(creations) ? creations : []) {
    if (!creation) continue;
    for (const url of [creation.watermarked_url, creation.url]) {
      if (typeof url === "string" && /^https?:\/\/[^\s/?#@]+(?:[/?][^\s#]*)?$/i.test(url.trim())) return url.trim();
    }
  }
  return "";
}

export function parseTaskResult(ctx, body) {
  body = plainObject(body);
  if (!body) return { status: "UNKNOWN", reason: "invalid response body" };
  const statuses = { created: "SUBMITTED", queueing: "SUBMITTED", processing: "IN_PROGRESS", success: "SUCCESS", failed: "FAILURE" };
  const status = statuses[body.state];
  if (!status) return { status: "UNKNOWN", reason: "unknown task state: " + String(body.state || "") };
  const url = creationVideoURL(body.creations);
  if (status === "SUCCESS" && !url) return { status: "FAILURE", reason: "video task succeeded without a video" };
  const result = { status: status, reason: body.state === "failed" ? body.err_code || "" : "" };
  if (url) result.url = url;
  return result;
}

function artifactVideoURL(ctx) {
  return creationVideoURL(P.extractArtifactData(ctx).creations);
}

export function listArtifacts(task) {
  return task.status === "SUCCESS" && artifactVideoURL(task) ? [{ key: "video", type: "video" }] : [];
}

export function buildContentRequest(ctx) {
  if (ctx.artifactKey !== "video") throw new Error("artifact_not_found");
  const url = artifactVideoURL(ctx);
  if (!url) throw new Error("artifact_not_found");
  return { url: url, method: ctx.clientRequest.method, credentialless: true };
}

export function extractUsageOnComplete(_task, _taskResult, body) {
  if (
    !body ||
    !Object.prototype.hasOwnProperty.call(body, "credits") ||
    body.credits === undefined ||
    body.credits === null ||
    typeof body.credits === "boolean" ||
    Array.isArray(body.credits) ||
    (typeof body.credits === "string" && body.credits.trim() === "")
  ) {
    return null;
  }
  const credits = Number(body.credits);
  if (!Number.isFinite(credits) || credits <= 0) return null;
  return { credits: credits };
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
      if (req.metadata && trimmed(req.metadata.action)) throw new Error("metadata.action is not allowed");
      const input = P.parseResponsesInput(req);
      const prompt = input.prompt || trimmed(req.prompt);
      const images = [];
      for (const image of [req.image, req.input_reference].concat(req.images || [], input.images)) {
        if (trimmed(image) && !images.includes(trimmed(image))) images.push(trimmed(image));
      }
      if (!prompt && images.length === 0) throw new Error("input is required");
      const requestBody = { model: model, prompt: prompt };
      if (images.length) requestBody.images = images;
      if (Object.prototype.hasOwnProperty.call(req, "seconds")) requestBody.duration = req.seconds;
      else if (Object.prototype.hasOwnProperty.call(req, "duration")) requestBody.duration = req.duration;
      if (Object.prototype.hasOwnProperty.call(req, "size")) requestBody.size = req.size;
      if (Object.prototype.hasOwnProperty.call(req, "metadata")) requestBody.metadata = req.metadata;
      const action = actionFor(requestBody);
      const effectiveModel = resolvedModel({ upstreamModel: ctx.upstreamModel, model: model }, requestBody);
      requestSettings(requestBody, action, effectiveModel);
      return { kind: "submit", model: model, action: action, requestBody: requestBody };
    },
    renderEvents: function (ctx, task, previousState) {
      return P.renderProgressEvents(ctx, task, previousState, {});
    },
    renderFinal: function (ctx, _task) {
      return P.renderResponsesFinal(P.responsesVideoText(ctx), "vidu");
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
      if (req.metadata && trimmed(req.metadata.action)) throw new Error("metadata.action is not allowed");
      // vendorBody carries a native request's own body; clients of this protocol cannot set it.
      delete req.vendorBody;
      delete req.action;
      if (hasInputReferenceFile) {
        req.images = [{ __fileRef: "request_file:input_reference", encoding: "dataUrl", maxBytes: 15728640 }];
      } else {
        const image = trimmed(req.input_reference || req.image);
        if (image && (!Array.isArray(req.images) || req.images.length === 0)) req.images = [image];
      }
      const action = actionFor(req);
      const effectiveModel = resolvedModel({ upstreamModel: ctx.upstreamModel, model: model }, req);
      const seconds = req.seconds === undefined ? req.duration : req.seconds;
      if (seconds !== undefined) req.duration = Number(seconds);
      const settings = requestSettings(req, action, effectiveModel);
      req.duration = settings.duration;
      req.resolution = settings.resolution;
      return {
        kind: "submit",
        model: model,
        action: action,
        requestBody: Object.assign({}, req, { model: model }),
      };
    },
    render: function (ctx, task) {
      const opts = {};
      if (task.data && task.data.state === "failed" && task.data.err_code) opts.error = { message: task.data.err_code, code: task.data.err_code };
      return P.renderVideoFinal(task, opts);
    },
  },
};
