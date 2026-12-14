# Channel Availability

ADTY AI provides signed-in route observability on the console **Channel Status** page so you can verify model health before deploying workloads or choosing a model group for a new API key.

Sign in to the console and open **Channel Status** in the left navigation menu (or visit [https://www.adtyai.com/model-status](https://www.adtyai.com/model-status) after signing in; this page is available to signed-in users rather than as a public status page).

## Reading the Channel Status Dashboard

Check the source on each card. **Official service** describes a product, model, or region tracked by its vendor. **Site traffic** reflects completed requests on this site for the specified model or the entire group. Hybrid monitoring prioritizes recent local results and keeps vendor incidents visible. Active probes report tests of the selected model.

- **History** covers 24 one-hour intervals. Hover over a bar or focus it with the keyboard to see that hour’s source and result. Current site health uses consecutive outcomes in the last 10 minutes. An hourly bar can still show failures after a route recovers. Gray means insufficient evidence. Filtering by vendor leaves the summary of all visible groups unchanged.
- **Site success rate** is the fraction of eligible requests that succeeded in the last 24 hours. Retries count once. Each WebSocket turn counts separately. An asynchronous job counts when its outcome is first confirmed. Exhausted upstream credit and a final lack of available routes count as failures. Requests for models outside the group, invalid parameters, content refusals, insufficient customer balance, and client cancellations are excluded. If a write failure leaves gaps in the reporting window, the affected success rate is hidden. Small samples hide the percentage but repeated failures can still trigger a warning. Official availability uses the vendor’s stated period.
- **Latency** distinguishes time to first token, full response time, image generation, and task completion time. Time to first token starts with the request and ends at the first output. Metadata frames do not count. Only comparable observations with enough samples contribute to the displayed average.

Refreshing reloads the latest collected readings; it does not trigger an immediate vendor request. Official feeds update on their configured interval. If a refresh fails or a reading remains stale, retry later and check the vendor’s status page for its latest report. If a vendor reports normal service while this route is failing, use the local warning when choosing a group. Local statistics remain available when the vendor feed expires.

## Choosing a Concrete Model Group for Your API Key

On ADTY AI, every `sk-...` API key is bound to a **concrete model group** that you choose when creating the key. A model group defines:

- Which upstream channel pool serves your requests
- Which models are accessible to that key
- The pricing multiplier applied to token and image billing

### Recommended Selection Workflow

1. **Check the Pricing page** in the console to compare available concrete model groups, their supported model lists, and their billing multipliers.
2. **Cross-check [https://www.adtyai.com/model-status](https://www.adtyai.com/model-status)** to inspect the 24-hour heartbeat bars, latency, and success rate of the models you plan to call in that group.
3. **Create a dedicated API key** assigned to that specific model group.
4. **Verify available models** after creating the key by calling `GET https://api.adtyai.com/v1/models` (see [API Reference](/api/)).

::: tip Switching Model Groups Later
If your workload needs shift—for example, moving from a budget group to a high-throughput priority group—simply create a new API key bound to the target concrete model group (or update the key's group in the console if permitted) and update your client configuration.
:::

## Troubleshooting Route Failures

If you notice elevated latency or `502`/`503`/`504` responses in your client:

1. Check [https://www.adtyai.com/model-status](https://www.adtyai.com/model-status) to see whether an upstream provider is experiencing a regional or model-specific incident.
2. Check whether another concrete model group offering the same model shows green heartbeats and lower latency.
3. Copy the **Request ID** from **Usage Logs** if errors persist on a healthy-looking channel, and report it via the [Support Center](/guides/support).
