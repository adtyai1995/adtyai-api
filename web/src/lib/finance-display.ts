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
/** Matches platform terminology in historical financial labels and activity descriptions. */
export function mentionsRefund(value: string | null | undefined): boolean {
  return /refund|退款|退费|退費|退回款项|退回款項/i.test(value ?? '')
}

export function financialDisplayText(
  value: string | null | undefined,
  fallback = ''
): string {
  return value && !mentionsRefund(value) ? value : fallback
}
