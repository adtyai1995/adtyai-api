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
import type { DocSlug } from '../index'
import enAgents from './agents.md?raw'
import enCherryStudio from './cherry-studio.md?raw'
import enClaudeCode from './claude-code.md?raw'
import enCodexCli from './codex-cli.md?raw'
import enErrorsAndLimits from './errors-and-limits.md?raw'
import enFaq from './faq.md?raw'
import enModels from './models.md?raw'
import enOpenaiSdk from './openai-sdk.md?raw'
import enQuickstart from './quickstart.md?raw'
import enRoles from './roles.md?raw'

export const EN_DOCS: Record<DocSlug, string> = {
  quickstart: enQuickstart,
  models: enModels,
  roles: enRoles,
  'claude-code': enClaudeCode,
  'codex-cli': enCodexCli,
  'cherry-studio': enCherryStudio,
  'openai-sdk': enOpenaiSdk,
  agents: enAgents,
  'errors-and-limits': enErrorsAndLimits,
  faq: enFaq,
}
