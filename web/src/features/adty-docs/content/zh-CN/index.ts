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
import zhAgents from './agents.md?raw'
import zhCherryStudio from './cherry-studio.md?raw'
import zhClaudeCode from './claude-code.md?raw'
import zhCodexCli from './codex-cli.md?raw'
import zhErrorsAndLimits from './errors-and-limits.md?raw'
import zhFaq from './faq.md?raw'
import zhModels from './models.md?raw'
import zhOpenaiSdk from './openai-sdk.md?raw'
import zhQuickstart from './quickstart.md?raw'
import zhRoles from './roles.md?raw'

export const ZH_CN_DOCS: Record<DocSlug, string> = {
  quickstart: zhQuickstart,
  models: zhModels,
  roles: zhRoles,
  'claude-code': zhClaudeCode,
  'codex-cli': zhCodexCli,
  'cherry-studio': zhCherryStudio,
  'openai-sdk': zhOpenaiSdk,
  agents: zhAgents,
  'errors-and-limits': zhErrorsAndLimits,
  faq: zhFaq,
}
