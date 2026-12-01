import type { KnipConfig } from 'knip'

const config: KnipConfig = {
  entry: ['src/lib/route-lazy-component.tsx', 'scripts/adty/i18n-check.mjs'],
  ignore: ['src/components/ui/**'],
}

export default config
