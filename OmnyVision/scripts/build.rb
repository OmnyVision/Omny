require 'cgi'
require 'fileutils'
require 'json'
require 'pathname'
require 'rdoc'
require 'rdoc/markdown'
require 'rdoc/markup/to_html'

ROOT = Pathname.new(__dir__).parent
CONTENT = ROOT / 'content'
OUTPUT = ROOT / 'dist'
REFERENCE = CONTENT / 'reference'

def escape(value)
  CGI.escapeHTML(value)
end

def slug(value)
  CGI.unescapeHTML(value).downcase.gsub(/<[^>]*>/, '').gsub(/[^\p{L}\p{N}\s_-]/, '').gsub(/\s+/, '-')
end

def render(markdown)
  document = RDoc::Markdown.parse(markdown)
  document.accept(RDoc::Markup::ToHtml.new(RDoc::Options.new))
end

def render_article(markdown)
  blocks = []
  allocate = lambda do |html|
    token = "OMNYBLOCKPLACEHOLDER#{blocks.length}TOKEN"
    blocks << [token, html]
    "\n\n#{token}\n\n"
  end
  markdown = markdown.gsub(/^\x60{3,}([^\n]*)\n(.*?)^\x60{3,}[ \t]*$/m) do
    language, code = Regexp.last_match.captures
    if language.strip == 'mermaid'
      allocate.call("<div class=\"doc-diagram\"><pre class=\"mermaid\">#{escape(code.chomp)}</pre></div>")
    else
      allocate.call("<pre><code>#{escape(code.chomp)}</code></pre>")
    end
  end
  markdown = markdown.gsub(/^\|[^\n]*\|[ \t]*\n\|[ :|\-]+\|[ \t]*\n(?:\|[^\n]*\|[ \t]*(?:\n|$))*/) do |table|
    rows = table.lines
    heading = rows.shift
    rows.shift
    cells = lambda do |line, tag|
      line.strip[1...-1].split(/(?<!\\)\|/, -1).map do |cell|
        inline = render(cell.strip.gsub('\\|', '|')).strip.sub(/\A<p>/, '').sub(%r{</p>\z}, '')
        "<#{tag}>#{inline}</#{tag}>"
      end.join
    end
    body = rows.map { |row| "<tr>#{cells.call(row, 'td')}</tr>" }.join
    allocate.call("<div class=\"table-scroll\"><table><thead><tr>#{cells.call(heading, 'th')}</tr></thead><tbody>#{body}</tbody></table></div>")
  end

  html = render(markdown)
  blocks.each { |token, block| html = html.sub("<p>#{token}</p>") { block } }
  headings = []
  html = html.gsub(%r{<h([1-6])[^>]*>(.*?)<span><a href="#label-.*?</span></h\1>}m) do
    level, label = Regexp.last_match.captures
    id = slug(label)
    base = id
    suffix = 1
    while headings.any? { |heading| heading[:id] == id }
      id = "#{base}-#{suffix}"
      suffix += 1
    end
    plain = CGI.unescapeHTML(label.gsub(/<[^>]*>/, ''))
    headings << { level: level, label: plain, id: id }
    "<h#{level} id=\"#{escape(id)}\">#{label}</h#{level}>"
  end
  [html, headings]
end

def title(markdown)
  markdown.lines.find { |line| line.start_with?('# ') }.sub(/^# /, '').strip.sub(/^Omny\s+—\s+/, '')
end

def source_files(pattern)
  REFERENCE.glob(pattern).sort
end

release_sources = source_files('release-notes/*.md').reject { |path| path.basename.to_s.include?('HARDENING') }
releases = "# Примечания к выпускам\n\n" + release_sources.reverse.map do |path|
  "- [#{title(path.read(encoding: 'UTF-8'))}](#{path.relative_path_from(REFERENCE)})"
end.join("\n")
groups = {
  'Начало работы' => [CONTENT / 'index.md', CONTENT / 'quick-start.md', REFERENCE / 'Architecture.md'],
  'Настройки и развёртывание' => source_files('settings/*.md'),
  'Мониторинг и эксплуатация' => %w[monitoring agent agent_protocol server proxy discovery triggers_events database frontend migration roadmap].map { |name| REFERENCE / "docs_#{name}.md" },
  'API Omny' => [REFERENCE / 'docs_api.md', *source_files('api/*.md')],
  'Справочник компонентов' => source_files('doc_as_code/*.md'),
  'Выпуски' => [CONTENT / 'releases.md', *release_sources]
}

documents = {}
groups.each do |group, paths|
  paths.each do |path|
    markdown = path.basename.to_s == 'releases.md' ? releases : path.read(encoding: 'UTF-8')
    html, headings = render_article(markdown)
    documents[path] = {
      title: title(markdown), html: html, headings: headings,
      group: group, name: path.basename('.md').to_s + '.html'
    }
  end
end

aliases = documents.keys.to_h do |path|
  [path.relative_path_from(CONTENT).to_s.delete_prefix('reference/'), path]
end
aliases['README.md'] = CONTENT / 'index.md'

def resolve_links(html, path, documents, aliases)
  html.gsub(%r{<a href="([^"]+)">(.*?)</a>}m) do |original|
    url, label = Regexp.last_match.captures
    decoded_url = CGI.unescapeHTML(url)
    if decoded_url.match?(%r{\Ahttps?://}i)
      next original
    end

    relative, fragment = decoded_url.split('#', 2)
    normalized = path.dirname.join(relative.to_s).cleanpath.to_s
    content_path = normalized.delete_prefix(CONTENT.to_s + '/').delete_prefix('reference/')
    target = relative.to_s.empty? ? path : aliases[content_path] || aliases[relative]
    if target && documents.key?(target)
      doc = documents.fetch(target)
      anchor = fragment && slug(CGI.unescape(fragment))
      anchor = nil unless doc[:headings].any? { |heading| heading[:id] == anchor }
      href = target == path && anchor ? "##{anchor}" : doc[:name] + (anchor ? "##{anchor}" : '')
      "<a href=\"#{escape(href)}\">#{label}</a>"
    else
      "<span class=\"doc-unavailable\" title=\"См. исходный файл в OmnyDocs: #{escape(decoded_url)}\">#{label}</span>"
    end
  end
end

if documents.values.map { |doc| doc[:name] }.uniq.length != documents.length
  abort 'Названия страниц документации должны быть уникальными.'
end
FileUtils.mkdir_p(OUTPUT / 'docs')
FileUtils.cp(ROOT / 'site/index.html', OUTPUT)
FileUtils.cp_r(ROOT / 'site/assets', OUTPUT)

documents.each do |path, doc|
  navigation = groups.map do |group, items|
    list = items.map do |item|
      entry = documents.fetch(item)
      current = item == path ? ' aria-current="page"' : ''
      "<li><a href=\"#{escape(entry[:name])}\"#{current}>#{escape(entry[:title])}</a></li>"
    end.join
    "<details#{group == doc[:group] ? ' open' : ''}><summary>#{escape(group)}</summary><ul>#{list}</ul></details>"
  end.join
  toc = doc[:headings].select { |entry| %w[2 3].include?(entry[:level]) }.map do |entry|
    "<li class=\"level-#{entry[:level]}\"><a href=\"##{escape(entry[:id])}\">#{escape(entry[:label])}</a></li>"
  end.join
  body = resolve_links(doc[:html], path, documents, aliases)
  source = path.to_s.start_with?(REFERENCE.to_s + '/') ? "<p class=\"doc-source\">Источник в OmnyDocs <code>#{escape(path.relative_path_from(REFERENCE).to_s)}</code></p>" : ''
  (OUTPUT / 'docs' / doc[:name]).write(<<~HTML)
    <!doctype html>
    <html lang="ru">
    <head>
    <meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
    <title>#{escape(doc[:title])} · Документация Omny</title>
    <link rel="stylesheet" href="../assets/style.css">
    <script defer src="../assets/config.js"></script>
    <script defer src="../assets/main.js"></script>
    <script defer src="../assets/doc-index.js"></script>
    <script defer src="../assets/docs.js"></script>
    #{body.include?('<pre class="mermaid">') ? '<script defer src="../assets/vendor/mermaid.min.js"></script><script defer src="../assets/diagrams.js"></script>' : ''}
    </head>
    <body>
    <a class="skip" href="#main">К содержимому</a>
    <header class="top"><div class="wrap top-inner">
      <a class="brand" href="../index.html"><span class="brand-mark" aria-hidden="true"><i></i><i></i><i></i><i></i></span>Omny</a>
      <nav aria-label="Основная навигация"><a href="index.html">Документация</a><a href="quick-start.html">Быстрый старт</a></nav>
      <div class="contacts" data-contacts></div>
    </div></header>
    <div class="docs-wrap">
      <aside class="docs-sidebar"><details data-doc-sidebar open><summary class="mobile-doc-nav">Разделы и поиск</summary><div>
        <label for="doc-search">Поиск по документации</label>
        <input id="doc-search" type="search" placeholder="Например, ServerActive">
        <p class="doc-search-count" role="status" hidden></p>
        <ul id="doc-results" hidden></ul>
        <nav id="doc-navigation" aria-label="Разделы документации">#{navigation}</nav>
      </div></details></aside>
      <main id="main" class="docs-content"><p class="crumb">#{escape(doc[:group])}</p>#{body}#{source}</main>
      #{toc.empty? ? '' : "<nav class=\"toc\" aria-label=\"На этой странице\"><strong>На этой странице</strong><ul>#{toc}</ul></nav>"}
    </div>
    </body></html>
  HTML
end

index = documents.values.map do |doc|
  { title: doc[:title], href: doc[:name], group: doc[:group],
    text: CGI.unescapeHTML(doc[:html].gsub(/<[^>]*>/, ' ')).gsub(/\s+/, ' ').strip }
end
(OUTPUT / 'assets' / 'doc-index.js').write("window.omnyDocs = #{JSON.generate(index)};\n")
puts "OmnyVision: #{documents.length} глав в #{OUTPUT}"
