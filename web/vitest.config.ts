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
import path from 'node:path'

import { defineConfig } from 'vitest/config'

export default defineConfig({
  test: {
    // Keep the full suite within the per-test timeout on high-core CI hosts.
    // Vitest otherwise starts one isolated worker per file, and cold-start
    // contention can make otherwise deterministic UI tests time out.
    maxWorkers: 8,
    // A few integration-style UI tests intentionally wait through several
    // debounced requests; allow cold WSL/CI startup without hiding hangs.
    testTimeout: 10_000,
  },
  resolve: {
    alias: {
      '@': path.resolve(import.meta.dirname, 'src'),
    },
  },
})
