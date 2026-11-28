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
import {
  DEFAULT_THEME_CUSTOMIZATION,
  type ThemeCustomization,
} from '@/lib/theme-customization'

const FIXED_CUSTOMIZATION_STATE: {
  defaults: ThemeCustomization
  customization: ThemeCustomization
} = {
  defaults: DEFAULT_THEME_CUSTOMIZATION,
  customization: DEFAULT_THEME_CUSTOMIZATION,
}

/**
 * Compatibility stub returning the fixed default theme customization.
 * Theme presets and customizer controls have been removed in favor of the
 * official Light / Dark theme.
 */
export function useThemeCustomization() {
  return FIXED_CUSTOMIZATION_STATE
}
