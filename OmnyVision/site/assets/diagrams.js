mermaid.initialize({
  startOnLoad: false,
  theme: 'dark',
  securityLevel: 'strict',
  flowchart: { htmlLabels: false, useMaxWidth: false }
});
mermaid.run({ querySelector: '.doc-diagram .mermaid' });
