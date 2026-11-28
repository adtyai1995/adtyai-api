export const meta = {
  apiVersion: 1,
  key: "vidu",
  name: "Vidu",
  icon: "Vidu.Color",
  description: {
    en: "Shengshu Vidu video generation from text, images, keyframes or references",
    zh: "生数 Vidu 视频生成（文生视频、图生视频、首尾帧、参考生视频）",
  },
  version: "1.1.0",
  author: { name: "QuantumNous" },
  channelTypes: [52],
  models: [
    "viduq4-preview",
    "viduq3-pro",
    "viduq3-mix",
    "viduq3-drama",
    "viduq3-ad",
    "viduq3-turbo",
    "viduq2-pro",
    "viduq2-turbo",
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
      enum: ["360p", "540p", "720p", "1080p"],
      enumLabels: {
        "360p": { en: "360p", zh: "360p" },
        "540p": { en: "540p", zh: "540p" },
        "720p": { en: "720p", zh: "720p" },
        "1080p": { en: "1080p", zh: "1080p" },
      },
      description: { en: "Output video resolution", zh: "输出视频分辨率" },
    },
  },
  // credits is 0 in examples because this plugin does not estimate vendor credits;
  // schema completeness requires the key. Actual credits arrive from upstream.
  usageExamples: [
    { label: "q2 5s 720p", facts: { credits: 0, duration: 5, resolution: "720p" } },
    { label: "q1 5s 1080p", facts: { credits: 0, duration: 5, resolution: "1080p" } },
    { label: "2.0 4s 360p", facts: { credits: 0, duration: 4, resolution: "360p" } },
    { label: "2.0 4s 720p", facts: { credits: 0, duration: 4, resolution: "720p" } },
    { label: "2.0 8s 720p", facts: { credits: 0, duration: 8, resolution: "720p" } },
  ],
  // Vidu request and response bodies, for clients and for a downstream New API
  // gateway.
  routes: [
    { method: "POST", path: "/vidu/ent/v2/text2video", type: "submit", decode: "createTask", render: "taskCreated" },
    { method: "POST", path: "/vidu/ent/v2/img2video", type: "submit", decode: "createTask", render: "taskCreated" },
    { method: "POST", path: "/vidu/ent/v2/start-end2video", type: "submit", decode: "createTask", render: "taskCreated" },
    { method: "POST", path: "/vidu/ent/v2/reference2video", type: "submit", decode: "createTask", render: "taskCreated" },
    { method: "GET", path: "/vidu/ent/v2/tasks/:task_id/creations", type: "query", render: "taskStatus" },
  ],
  protocols: [{ name: "openai_responses", supports: ["stream", "sync", "background"] }, "openai_video"],
};

const RESOLUTIONS = ["360p", "540p", "720p", "1080p"];

// The submit route names the action; one or two reference images would
// otherwise read as image-to-video or first-and-last-frame.
const ROUTE_ACTIONS = {
  text2video: "text_to_video",
  img2video: "image_to_video",
  "start-end2video": "first_tail_to_video",
  reference2video: "reference_to_video",
};

const P = utils.protocol;
const trimmed = P.trimmed;
const plainObject = P.plainObject;
const filePlaceholder = P.filePlaceholder;

const ALLOWED_ACTIONS = ["text_to_video", "image_to_video", "first_tail_to_video", "reference_to_video"];

// On a New API channel the same plugin answers on another gateway, which
// serves the Vidu wire format on the prefixed native routes and takes its own
// token as a Bearer header.
function viaGateway(ctx) {
  return Boolean(ctx.upstream && ctx.upstream.kind === "new_api");
}

function apiRoot(ctx) {
  return ctx.baseUrl + (viaGateway(ctx) ? "/vidu" : "") + "/ent/v2";
}

function authorization(ctx) {
  return (viaGateway(ctx) ? "Bearer " : "Token ") + ctx.apiKey;
}

function isQ2Model(model) {
  return String(model || "").indexOf("viduq2") === 0;
}

function defaultDuration(model) {
  if (model === "vidu2.0") return 4;
  return 5;
}

function defaultResolution(model) {
  if (isQ2Model(model)) return "720p";
  if (model === "vidu2.0") return "360p";
  return "1080p";
}

function normalizeResolution(value, model) {
  if (model === "viduq1") return "1080p";
  const raw = trimmed(value).toLowerCase();
  if (RESOLUTIONS.indexOf(raw) >= 0) return raw;
  const parts = raw.replace("*", "x").split("x");
  if (parts.length === 2) {
    const width = Number(parts[0]);
    const height = Number(parts[1]);
    if (width > 0 && height > 0) {
      const max = Math.max(width, height);
      if (max >= 1920) return "1080p";
      if (max >= 1280) return "720p";
      if (max >= 960) return "540p";
      return "360p";
    }
  }
  return defaultResolution(model);
}

function outboundDuration(req, model) {
  if (req && req.duration !== undefined && req.duration !== null && req.duration !== "") {
    const n = Number(req.duration);
    if (!Number.isInteger(n) || n <= 0 || n > 3600) {
      throw new Error("seconds must be between 1 and 3600");
    }
    return n;
  }
  return defaultDuration(model);
}

function outboundResolution(req, model) {
  if (req && req.resolution) return normalizeResolution(req.resolution, model);
  const metadata = (req && req.metadata) || {};
  if (metadata.resolution) return normalizeResolution(metadata.resolution, model);
  if (req && req.size) return normalizeResolution(req.size, model);
  return defaultResolution(model);
}

function viduImages(req) {
  if (Array.isArray(req && req.images) && req.images.length) return req.images;
  const metadata = plainObject(req && req.metadata);
  if (metadata && Array.isArray(metadata.images) && metadata.images.length) return metadata.images;
  return [];
}

function hasViduImages(req, hasInputReferenceFile) {
  if (hasInputReferenceFile) return true;
  if (viduImages(req).length > 0) return true;
  return Boolean(trimmed(req && req.input_reference) || trimmed(req && req.image));
}

function validateViduCombo(model, duration, resolution, hasImages) {
  if (model === "vidu2.0" && !hasImages) {
    throw new Error("vidu2.0 does not support text-to-video");
  }
  if (model === "viduq1") {
    if (duration !== undefined && Number(duration) !== 5) throw new Error("viduq1 duration must be 5");
    return;
  }
  if (model === "vidu2.0") {
    const n = duration === undefined ? 4 : Number(duration);
    if (n === 4) {
      if (["360p", "720p", "1080p"].indexOf(resolution) < 0) throw new Error("vidu2.0 duration 4 only allows resolution 360p, 720p, or 1080p");
      return;
    }
    if (n === 8) {
      if (resolution !== "720p") throw new Error("vidu2.0 duration 8 only allows resolution 720p");
      return;
    }
    throw new Error("vidu2.0 duration must be 4 or 8");
  }
  if (isQ2Model(model)) {
    if (duration === undefined) return;
    const n = Number(duration);
    if (!Number.isInteger(n) || n < 1 || n > 10) throw new Error("viduq2 duration must be between 1 and 10");
    return;
  }
  if (duration !== undefined) {
    const n = Number(duration);
    if (!Number.isInteger(n) || n <= 0 || n > 3600) throw new Error("seconds must be between 1 and 3600");
  }
}

function actionFor(req) {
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
  if (action === "reference_to_video" && isQ2Model(model)) model = "viduq2";
  return model;
}

function pathFor(action) {
  if (action === "image_to_video") return "/img2video";
  if (action === "first_tail_to_video") return "/start-end2video";
  if (action === "reference_to_video") return "/reference2video";
  return "/text2video";
}

export const native = {
  createTask: function (ctx) {
    if (!ctx.body || ctx.body.kind !== "json") throw new Error("JSON body required");
    const rawBody = plainObject(ctx.body.value);
    if (!rawBody) throw new Error("request body must be an object");
    const body = P.stripUnsafeKeys(rawBody);
    const model = trimmed(body.model);
    if (!model) throw new Error("model is required");
    const action = ROUTE_ACTIONS[ctx.path.slice(ctx.path.lastIndexOf("/") + 1)];
    if (!action) throw new Error("unsupported vidu route");
    // The other Vidu fields ride in metadata, which buildSubmitRequest
    // spreads back into the body.
    const metadata = Object.assign({}, body);
    delete metadata.model;
    delete metadata.action;
    const requestBody = { model: model, action: action, metadata: metadata };
    for (const key of ["images", "prompt", "duration", "resolution"]) {
      delete metadata[key];
      if (body[key] !== undefined && body[key] !== null) requestBody[key] = body[key];
    }
    const effectiveModel = resolvedModel({ model: model }, requestBody);
    const duration = requestBody.duration === undefined ? undefined : Number(requestBody.duration);
    validateViduCombo(effectiveModel, duration, outboundResolution(requestBody, effectiveModel), hasViduImages(requestBody, false));
    return { kind: "submit", model: model, action: action, requestBody: requestBody };
  },
  taskCreated: function (ctx, task) {
    return Object.assign({}, plainObject(task.data) || {}, { task_id: task.task_id });
  },
  // The poller can fail a task whose snapshot was still processing; that
  // snapshot is rendered failed so a downstream gateway reads the same state.
  taskStatus: function (ctx, task) {
    const output = Object.assign({}, plainObject(task.data) || {}, { id: task.task_id });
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

export function buildSubmitRequest(ctx) {
  const req = P.stripUnsafeKeys(plainObject(ctx.requestBody) || {});
  const action = actionFor(req);
  const metadata = P.stripUnsafeKeys(plainObject(req.metadata) || {});
  delete metadata.action;
  const model = resolvedModel(ctx, req);
  const resolvedImages = viduImages(req);
  const images = resolvedImages.length ? resolvedImages.map(filePlaceholder) : null;
  const duration = outboundDuration(req, model);
  const resolution = outboundResolution(req, model);
  validateViduCombo(
    model,
    req && req.duration !== undefined && req.duration !== null && req.duration !== "" ? duration : undefined,
    resolution,
    hasViduImages(req, false)
  );
  // metadata carries the other Vidu fields and cannot replace the billed
  // model, duration, resolution, or validated images.
  const body = Object.assign({ prompt: req.prompt || null, movement_amplitude: "auto" }, metadata, {
    images: images,
    model: model,
    duration: duration,
    resolution: resolution,
  });
  delete body.action;
  if (!body.prompt) delete body.prompt;
  if (!body.bgm) delete body.bgm;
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
  const model = resolvedModel(ctx, req);
  const duration = outboundDuration(req, model);
  const resolution = outboundResolution(req, model);
  validateViduCombo(
    model,
    req.duration !== undefined && req.duration !== null && req.duration !== "" ? duration : undefined,
    resolution,
    hasViduImages(req, false)
  );
  return { duration: duration, resolution: resolution };
}

export function buildQueryRequest(ctx) {
  return {
    url: apiRoot(ctx) + "/tasks/" + encodeURIComponent(ctx.taskId) + "/creations",
    method: "GET",
    headers: { Accept: "application/json", Authorization: authorization(ctx) },
  };
}

export function parseTaskResult(ctx, body) {
  body = plainObject(body);
  if (!body) return { status: "UNKNOWN", reason: "invalid response body" };
  const statuses = { created: "SUBMITTED", queueing: "SUBMITTED", processing: "IN_PROGRESS", success: "SUCCESS", failed: "FAILURE" };
  const status = statuses[body.state];
  if (!status) return { status: "UNKNOWN", reason: "unknown task state: " + String(body.state || "") };
  const url = body.creations && body.creations.length ? body.creations[0].url || "" : "";
  const result = { status: status, reason: body.state === "failed" ? body.err_code || "" : "" };
  if (url) result.url = url;
  return result;
}

function artifactVideoURL(ctx) {
  const creations = P.extractArtifactData(ctx).creations;
  return Array.isArray(creations) && creations.length ? String(creations[0].url || "").trim() : "";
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
      const effectiveModel = resolvedModel({ upstreamModel: ctx.upstreamModel, model: model }, requestBody);
      const duration = requestBody.duration === undefined ? undefined : Number(requestBody.duration);
      validateViduCombo(effectiveModel, duration, outboundResolution(requestBody, effectiveModel), hasViduImages(requestBody, false));
      return { kind: "submit", model: model, action: actionFor(requestBody), requestBody: requestBody };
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
      delete req.action;
      if (hasInputReferenceFile) {
        req.images = [{ __fileRef: "request_file:input_reference", encoding: "dataUrl", maxBytes: 15728640 }];
      } else {
        const image = trimmed(req.input_reference || req.image);
        if (image && (!Array.isArray(req.images) || req.images.length === 0)) req.images = [image];
      }
      const effectiveModel = resolvedModel({ upstreamModel: ctx.upstreamModel, model: model }, req);
      const seconds = req.seconds === undefined ? req.duration : req.seconds;
      if (seconds !== undefined) req.duration = Number(seconds);
      else req.duration = defaultDuration(effectiveModel);
      req.resolution = outboundResolution(req, effectiveModel);
      const hasImages = hasViduImages(req, hasInputReferenceFile);
      validateViduCombo(effectiveModel, req.duration, req.resolution, hasImages);
      return {
        kind: "submit",
        model: model,
        action: actionFor(req),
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
