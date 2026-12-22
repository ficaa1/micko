// Copy buttons: [data-copy] copies its value, and every install command and code block gets a button.
(() => {
  const status = document.querySelector('[role=status]');
  document.querySelectorAll('.ways code, pre').forEach((code) => {
    const b = document.createElement('button');
    b.className = 'copy';
    b.dataset.copy = code.textContent.trim();
    b.innerHTML = '<b>Copy</b>';
    code.after(b);
  });
  document.querySelectorAll('[data-copy]').forEach((b) => {
    const label = b.querySelector('b');
    const say = (word) => { label.textContent = status.textContent = word; setTimeout(() => { label.textContent = 'Copy'; status.textContent = ''; }, 1600); };
    b.addEventListener('click', () => navigator.clipboard.writeText(b.dataset.copy).then(() => say('Copied'), () => {
      // Without clipboard access, select the text so the usual shortcut copies it.
      getSelection().selectAllChildren(b.querySelector('span') || b.previousElementSibling);
      say('Selected');
    }));
  });
})();
