const sidebar = document.querySelector('[data-doc-sidebar]');
const desktop = window.matchMedia('(min-width: 801px)');
function adjustSidebar(event) {
  sidebar.open = event.matches;
}
adjustSidebar(desktop);
desktop.addEventListener('change', adjustSidebar);

const search = document.getElementById('doc-search');
const results = document.getElementById('doc-results');
const navigation = document.getElementById('doc-navigation');
const count = document.querySelector('.doc-search-count');

const normalize = (text) => text.toLocaleLowerCase('ru').replaceAll('ё', 'е');
const index = window.omnyDocs.map((entry) => ({
  ...entry,
  normalizedTitle: normalize(entry.title),
  normalizedText: normalize(entry.text),
}));

search.addEventListener('input', () => {
  const terms = normalize(search.value.trim()).split(/\s+/).filter(Boolean);
  const active = terms.length > 0;
  navigation.hidden = active;
  results.hidden = !active;
  count.hidden = !active;
  results.replaceChildren();
  if (!active) return;

  const matches = index
    .filter((entry) => terms.every((term) =>
      entry.normalizedTitle.includes(term) || entry.normalizedText.includes(term)))
    .sort((left, right) =>
      terms.filter((term) => right.normalizedTitle.includes(term)).length -
      terms.filter((term) => left.normalizedTitle.includes(term)).length);

  count.textContent = matches.length ? `Найдено глав: ${matches.length}` : 'Главы не найдены.';
  for (const result of matches) {
    const row = document.createElement('li');
    const link = document.createElement('a');
    link.href = result.href;
    link.textContent = result.title;
    const group = document.createElement('small');
    group.textContent = result.group;
    link.append(group);
    row.append(link);
    results.append(row);
  }
});
