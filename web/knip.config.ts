import type { KnipConfig } from 'knip'

const config: KnipConfig = {
  entry: [
    'src/lib/route-lazy-component.tsx',
    'scripts/adty/prune-en-locale-loader.mjs',
    'scripts/adty/katex-woff2-loader.mjs',
  ],
  ignore: ['src/components/ui/**', 'src/routeTree.gen.ts'],
  ignoreDependencies: ['tailwindcss', 'tw-animate-css'],
}

export default config
