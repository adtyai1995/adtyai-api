/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
export const monitorDefaults = {
  'console_setting.uptime_kuma_groups': '[]',
  'console_setting.model_probe_interval_minutes': 10,
  'console_setting.image_probe_interval_minutes': 60,
  'console_setting.model_probe_timeout_seconds': 15,
  'console_setting.uptime_kuma_enabled': true,
  'console_setting.active_probe_enabled': false,
  'console_setting.official_status_enabled': true,
  'console_setting.traffic_enabled': true,
  'console_setting.official_status_interval_minutes': 5,
  'console_setting.status_stale_minutes': 15,
  'console_setting.status_min_samples': 100,
  'console_setting.status_failure_threshold': 3,
  'console_setting.status_recovery_threshold': 3,
  'console_setting.official_status_sources': '[]',
}

export type MonitorSettings = typeof monitorDefaults
