# Channel Availability

ADTY AI provides signed-in route observability on the console **Channel Status** page so you can verify model health before deploying workloads or choosing a model group for a new API key.

Sign in to the console and open **Channel Status** in the left navigation menu (or visit [https://www.adtyai.com/model-status](https://www.adtyai.com/model-status) after signing in; this page is available to signed-in users rather than as a public status page).

## Reading the Channel Status Dashboard

Each group card shows the latest result for its configured primary probe in the past 24 hours. A successful probe displays **Healthy**, a failed probe displays **Abnormal**, and a dash means the group has no result.

The summary in the top right includes all monitored groups visible to you, even when you filter by platform. It shows **All operational** when every group succeeds, **Partial outage** when there are both successes and failures, and **Service disruption** when every group fails. If the available results cannot establish one of those states, it shows **Insufficient probe data**.

### 1. 24-Hour Heartbeat Bars

The strip shows up to 24 recent probes in chronological order. A green bar marks a successful probe and a red bar marks a failure. Gray bars fill unused slots. Hover over a recorded probe to see its time and latency when available.

### 2. Latency Metrics

Latency reflects how quickly the upstream route responds during health checks. Comparing latency across concrete groups helps you decide between ultra-responsive interactive coding routes (such as Claude Code or Codex CLI) and cost-optimized batch routes.

### 3. Success Rate

Success rate is the percentage of valid probes that succeeded in the past 24 hours. A group can have a high success rate and still show **Abnormal** if its latest probe failed.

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
