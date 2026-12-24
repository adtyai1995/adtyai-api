# Channel Availability

Sign in and open [Channel Status](https://www.adtyai.com/model-status). Filter by provider or sort by price multiplier, success rate, average latency, or group status.

## Reading the Channel Status Dashboard

Channel Status shows the last 24 hours of monitoring history. Your administrator selects a source for each group. Overview shows the same group status and measured success rate.

The summary tells you whether all groups are healthy, some have issues, or all have issues. It covers all groups visible on your site, regardless of the provider filter. Groups marked **No data** or **Stale data** do not count. If no group has a current reading, the summary is hidden.

- **Group and multiplier** show the group name and the price multiplier for your account. Select **Create API Key** at the bottom of a card to preselect that group when creating an API key.
- **Monitored model** identifies the representative model. See **Pricing** for the complete model list.
- **Group status** reflects the selected source. A provider feed can cover a service component or region shared by several groups. A provider may report normal operation while an individual route is failing. For groups monitored through real traffic, the site assesses recent requests. Too few samples cannot establish normal operation, but repeated failures can still indicate a problem. For hybrid groups, both the status and the last check time come from the provider feed. Active probe groups show probe results.
- **Average latency and success rate** use the last 24 hours of site traffic or, for active monitoring, probe results. A dash indicates unavailable, insufficient, or expired data. Provider-only groups have no local metrics.
- **Latency sorting** compares similar measurements only. Time to first token is ranked separately from full response time, image generation, tasks, and active probes.
- **Hourly history** shows the start and end of the recorded period in Shanghai time (UTC+8). Hover over a bar or use the arrow keys to check its source and status. Provider readings can appear even in hours without user requests. Gray means no valid reading.

With auto-refresh enabled, the page requests fresh readings as measurements expire. With it off, the time range stays fixed until you refresh. Provider feeds update on their own schedule.

## Choosing a Concrete Model Group for Your API Key

On ADTY AI, every `sk-...` API key is bound to a **concrete model group** that you choose when creating the key. A model group defines:

- Which upstream channel pool serves your requests
- Which models are accessible to that key
- The pricing multiplier applied to token and image billing

### Recommended Selection Workflow

1. **Check the Pricing page** in the console to compare available concrete model groups, their supported model lists, and their billing multipliers.
2. **Open [Channel Status](https://www.adtyai.com/model-status)** to compare group status and measured success rates.
3. **Create a dedicated API key** assigned to that specific model group.
4. **Verify available models** after creating the key by calling `GET https://api.adtyai.com/v1/models` (see [API Reference](/api/)).

::: tip Switching Model Groups Later
If your workload needs shift—for example, moving from a budget group to a high-throughput priority group—simply create a new API key bound to the target concrete model group (or update the key's group in the console if permitted) and update your client configuration.
:::

## Troubleshooting Route Failures

If you notice elevated latency or `502`/`503`/`504` responses in your client:

1. Open [Channel Status](https://www.adtyai.com/model-status) and check the readings and their sources for the affected period.
2. Compare status and success rates across groups that offer the same model.
3. Copy the **Request ID** from **Usage Logs** if errors persist on a healthy-looking channel, and report it via the [Support Center](/guides/support).
