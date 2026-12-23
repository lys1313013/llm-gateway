import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import ConversationPreview from './ConversationPreview'
import { ThemeProvider } from './theme/ThemeContext'

function preview(url: string) {
  const content = [{ type: 'image_url', image_url: { url } }]
  const requestData = { messages: [{ role: 'user', content }] }
  return renderToStaticMarkup(
    <ThemeProvider>
      <ConversationPreview requestData={requestData} responseData={null} protocol="openai" />
    </ThemeProvider>,
  )
}

describe('conversation image privacy', () => {
  it('shows only the origin and a consent button for remote images', () => {
    const markup = preview('https://images.example/path?token=private')
    expect(markup).toContain('加载外部图片')
    expect(markup).toContain('https://images.example')
    expect(markup).not.toContain('token=private')
    expect(markup).not.toContain('<img')
  })

  it('displays inline raster images immediately', () => {
    expect(preview('data:image/png;base64,QUJD')).toContain('src="data:image/png;base64,QUJD"')
  })

  it.each(['file:///tmp/test.png', 'data:text/html;base64,QUJD', '/api/auth/me', 'https://user:secret@images.example/'])(
    'does not request unsupported sources (%s)', url => {
      const markup = preview(url)
      expect(markup).not.toContain('<img')
      expect(markup).not.toContain('加载外部图片')
    })
})
