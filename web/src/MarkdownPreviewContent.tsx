import { renderToString } from 'katex'
import Markdown, { defaultUrlTransform } from 'react-markdown'
import remarkGfm from 'remark-gfm'
import remarkMath from 'remark-math'
import 'katex/dist/katex.min.css'

function Formula({ source, displayMode }: { source: string; displayMode: boolean }) {
  try {
    const html = renderToString(source, { displayMode, trust: false, maxSize: 20, maxExpand: 500 })
    return <span dangerouslySetInnerHTML={{ __html: html }} />
  } catch {
    return <code className="katex-error" title="公式无法解析">{source}</code>
  }
}

function transformPreviewUrl(url: string) {
  if (url.startsWith('material:')) return url
  return defaultUrlTransform(url)
}

export default function MarkdownPreviewContent({ content, projectId }: { content: string; projectId?: string }) {
  return <div className="markdown-preview-content" dir="auto">
    <Markdown
      skipHtml
      urlTransform={transformPreviewUrl}
      remarkPlugins={[remarkGfm, remarkMath]}
      components={{
        table: ({ children }) => <div className="markdown-preview-table-wrap"><table>{children}</table></div>,
        code: ({ className, children }) => {
          if (typeof children === 'string') {
            const classes = className?.split(/\s+/) ?? []
            if (classes.includes('math-inline') || classes.includes('math-display')) {
              return <Formula source={children} displayMode={classes.includes('math-display')} />
            }
          }
          return <code className={className}>{children}</code>
        },
        pre: ({ node, children }) => {
          const code = node?.children[0]
          const classes = code?.type === 'element' && code.tagName === 'code' ? code.properties.className : undefined
          return Array.isArray(classes) && classes.includes('math-display') ? <div>{children}</div> : <pre>{children}</pre>
        },
        a: ({ href, children }) => <a href={href} target="_blank" rel="noopener noreferrer">{children}</a>,
        img: ({ src, alt }) => {
          if (projectId && typeof src === 'string' && src.startsWith('material:')) {
            const materialId = src.slice('material:'.length).trim()
            if (materialId && !materialId.includes('/') && !materialId.includes('..')) {
              const previewSrc = `/api/v1/projects/${encodeURIComponent(projectId)}/materials/${encodeURIComponent(materialId)}/image-preview`
              return <figure className="markdown-preview-figure">
                <img src={previewSrc} alt={alt || '文档插图'} loading="lazy" />
                {alt && <figcaption>{alt}</figcaption>}
              </figure>
            }
          }
          return <span>{alt ? `［图片：${alt}］` : '［图片］'}</span>
        },
      }}
    >{content}</Markdown>
  </div>
}
