import path from 'node:path'
import { fileURLToPath } from 'node:url'

import { defineConfig, loadEnv, type RsbuildPlugin } from '@rsbuild/core'
import { pluginReact } from '@rsbuild/plugin-react'
import { pluginTailwindcss } from '@rsbuild/plugin-tailwindcss'
import type { CodeSplitCompilerPlugin } from '@tanstack/router-plugin'
import { tanstackRouter } from '@tanstack/router-plugin/rspack'

interface BabelImportSpecifierLike {
  type: string
  local?: { name: string }
  imported?: { type: string; name?: string }
}

interface BabelImportDeclarationLike {
  specifiers: BabelImportSpecifierLike[]
  source: { value: string; extra?: unknown }
}

const __dirname = path.dirname(fileURLToPath(import.meta.url))

export const routeLazyRecoveryCompilerPlugin: CodeSplitCompilerPlugin = {
  name: 'route-lazy-recovery',
  onSplitRouteProperty(ctx) {
    if (ctx.splitNodeMeta.splitStrategy !== 'lazyRouteComponent') return
    for (const statement of ctx.programPath.get('body')) {
      if (
        !statement.isImportDeclaration() ||
        statement.node.source.value !== '@tanstack/react-router'
      ) {
        continue
      }

      const declaration =
        statement.node as unknown as BabelImportDeclarationLike
      const lazySpecifiers = declaration.specifiers.filter(
        (specifier) =>
          specifier.type === 'ImportSpecifier' &&
          specifier.local?.name === ctx.lazyRouteComponentIdent &&
          specifier.imported?.type === 'Identifier' &&
          specifier.imported.name === 'lazyRouteComponent'
      )
      if (lazySpecifiers.length === 0) continue

      const otherSpecifiers = declaration.specifiers.filter(
        (specifier) => !lazySpecifiers.includes(specifier)
      )
      ctx.programPath.unshiftContainer('body', {
        ...declaration,
        specifiers: lazySpecifiers,
        source: {
          ...declaration.source,
          value: '@/lib/route-lazy-component',
          extra: undefined,
        },
      })
      if (otherSpecifiers.length > 0) {
        declaration.specifiers = otherSpecifiers
      } else {
        statement.remove()
      }
    }
  },
}

export default defineConfig(({ envMode }) => {
  const env = loadEnv({ mode: envMode, prefixes: ['VITE_'] })
  const serverUrl =
    process.env.VITE_REACT_APP_SERVER_URL ||
    env.rawPublicVars.VITE_REACT_APP_SERVER_URL ||
    'http://localhost:3000'

  const isProd = envMode === 'production'
  const devProxy = Object.fromEntries(
    (['/api', '/v1', '/mj', '/pg'] as const).map((key) => [
      key,
      { target: serverUrl, changeOrigin: true },
    ])
  ) as Record<string, { target: string; changeOrigin: boolean }>

  const stripAutoFaviconPlugin: RsbuildPlugin = {
    // Rsbuild auto-discovers public/favicon.ico even when html.favicon is
    // omitted and injects a duplicate <link rel="icon" href="/favicon.ico">
    // outside <!--adty-brand-icons-->, which leaks the main-site favicon on
    // white-label subsites. index.html already declares all brand icon tags
    // inside <!--adty-brand-icons--> so the Go server can rewrite them.
    name: 'strip-auto-favicon',
    setup(api) {
      api.modifyHTMLTags(({ headTags, bodyTags }) => ({
        headTags: headTags.filter(
          (tag) => !(tag.tag === 'link' && tag.attrs?.rel === 'icon')
        ),
        bodyTags,
      }))
    },
  }

  return {
    plugins: [
      pluginReact(),
      pluginTailwindcss({ optimize: false }),
      stripAutoFaviconPlugin,
    ],
    // Let Rsbuild keep dependencies shared by async routes in async chunks.
    // Grouping every TanStack or Base UI module into a named initial chunk
    // makes public pages download table, virtualization and editor primitives.
    source: {
      entry: {
        index: './src/main.tsx',
      },
      define: env.publicVars,
    },
    resolve: {
      alias: {
        '@': path.resolve(__dirname, './src'),
      },
    },
    html: {
      template: './index.html',
    },
    server: {
      host: '0.0.0.0',
      strictPort: false,
      proxy: devProxy,
    },
    output: {
      // Production optimizations
      minify: isProd,
      target: 'web',
      // adty: static assets can live on a separate CDN origin. Set PUBLIC_CDN_URL
      // (e.g. https://static.adtyai.com) at build time and every /static/* URL in
      // the emitted HTML and CSS is rewritten to that origin. Unset = same-origin,
      // exactly like before.
      assetPrefix: process.env.PUBLIC_CDN_URL || undefined,
      distPath: {
        root: 'dist',
      },
      // Rely on Rsbuild default legalComments ("linked" → per-chunk *.LICENSE.txt) in all modes.
      // Do not set "none" in production: that strips minifier-preserved third-party notices and
      // extracted license files, which some distributions require for open-source compliance.
    },
    performance: {
      // Remove console in production
      removeConsole: isProd ? ['log'] : false,
      buildCache: false,
    },
    tools: {
      rspack: {
        // adty: Rsbuild only handles `?raw` for its own asset types; the docs
        // import their Markdown as strings (features/adty-docs/content).
        // Prune identity entries from en.json at build time so the shipped
        // bundle stays tiny while the source file keeps every upstream key.
        module: {
          rules: [
            { test: /\.md$/, resourceQuery: /raw/, type: 'asset/source' },
            {
              test: /[\\/]@lobehub[\\/]icons-static-svg[\\/]icons[\\/][^\\/]+\.svg$/,
              type: 'asset/resource',
            },
            {
              test: /src[\\/]i18n[\\/]locales[\\/]en\.json$/,
              type: 'javascript/auto',
              use: [
                {
                  loader: path.resolve(
                    __dirname,
                    './scripts/adty/prune-en-locale-loader.mjs'
                  ),
                },
              ],
            },
          ],
        },
        plugins: [
          tanstackRouter({
            target: 'react',
            // Dev: avoid per-route async chunks (reduces white flash on navigation + faster HMR feedback).
            // Prod: keep route-based code splitting.
            autoCodeSplitting: isProd,
            codeSplittingOptions: isProd
              ? { compilerPlugins: [routeLazyRecoveryCompilerPlugin] }
              : undefined,
          }),
        ],
      },
    },
  }
})
