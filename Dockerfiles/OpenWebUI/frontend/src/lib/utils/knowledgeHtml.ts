import { injectCsp } from "$lib/utils/csp";

// Apply both policies. A shared document may use inline code and local data,
// but must not depend on the chat page's more permissive resource settings.
const policy =
  "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; font-src data:; base-uri 'none'; form-action 'none'";

// In srcdoc, #links resolve against the embedding page. Fix them inside the
// sandbox so the parent never parses the upload and View source stays exact.
const anchors = `<script>
  for (const link of document.querySelectorAll('a[href^="#"]')) {
    link.setAttribute('href', 'about:srcdoc' + link.getAttribute('href'));
  }
</script>`;

export function knowledgeHtml(html: string, serverPolicy: string) {
  // The doctype must precede the injected meta tags for standards mode.
  return (
    "<!doctype html>" +
    injectCsp(injectCsp(html, policy), serverPolicy) +
    anchors
  );
}
