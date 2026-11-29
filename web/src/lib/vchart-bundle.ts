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
  registerBuiltInAnimation,
  registerStageAnimation,
} from '@visactor/vchart/esm/animation/config'
import { registerAreaChart } from '@visactor/vchart/esm/chart/area/area'
import { registerBarChart } from '@visactor/vchart/esm/chart/bar/bar'
import { registerPieChart } from '@visactor/vchart/esm/chart/pie/pie'
import { registerSankeyChart } from '@visactor/vchart/esm/chart/sankey/sankey'
import { registerCartesianBandAxis } from '@visactor/vchart/esm/component/axis/cartesian/band-axis'
import { registerCartesianLinearAxis } from '@visactor/vchart/esm/component/axis/cartesian/linear-axis'
import { registerCartesianCrossHair } from '@visactor/vchart/esm/component/crosshair/cartesian'
import { registerLabel } from '@visactor/vchart/esm/component/label/label'
import { registerDiscreteLegend } from '@visactor/vchart/esm/component/legend/discrete/legend'
import { registerTitle } from '@visactor/vchart/esm/component/title/title'
import { registerTooltip } from '@visactor/vchart/esm/component/tooltip/tooltip'
import { ThemeManager, VChart } from '@visactor/vchart/esm/core'
import { registerElementActive } from '@visactor/vchart/esm/interaction/triggers/element-active'
import { registerElementActiveByLegend } from '@visactor/vchart/esm/interaction/triggers/element-active-by-legend'
import { registerElementHighlightByGroup } from '@visactor/vchart/esm/interaction/triggers/element-highlight-by-group'
import { registerElementHighlightByKey } from '@visactor/vchart/esm/interaction/triggers/element-highlight-by-key'
import { registerElementHighlightByLegend } from '@visactor/vchart/esm/interaction/triggers/element-highlight-by-legend'
import { registerElementHighlightByName } from '@visactor/vchart/esm/interaction/triggers/element-highlight-by-name'
import { registerFormatPlugin } from '@visactor/vchart/esm/plugin/chart/formatter'
import { registerDomTooltipHandler } from '@visactor/vchart/esm/plugin/components/tooltip-handler/dom-tooltip-handler'
import { registerVRenderAnimate } from '@visactor/vchart/esm/vrender-bridge'

const registerChartAnimate = () => {
  registerVRenderAnimate()
  registerBuiltInAnimation()
  registerStageAnimation()
}

// Single lazy-loaded bundle registering ONLY the chart types and plugins
// actually used across the dashboard and reseller overview (bar, area, pie,
// sankey + band/linear cartesian axes + DOM tooltip).
Reflect.apply(VChart.useRegisters, VChart, [
  [
    registerBarChart,
    registerAreaChart,
    registerPieChart,
    registerSankeyChart,
    registerCartesianLinearAxis,
    registerCartesianBandAxis,
    registerDiscreteLegend,
    registerTooltip,
    registerCartesianCrossHair,
    registerLabel,
    registerTitle,
    registerDomTooltipHandler,
    registerFormatPlugin,
    registerChartAnimate,
    registerElementActive,
    registerElementActiveByLegend,
    registerElementHighlightByLegend,
    registerElementHighlightByName,
    registerElementHighlightByGroup,
    registerElementHighlightByKey,
  ],
])

export { ThemeManager, VChart }
