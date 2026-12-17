document.addEventListener('DOMContentLoaded', function() {
    const codeBlocks = document.querySelectorAll('pre');
    if (!codeBlocks.length) {
        return;
    }

    codeBlocks.forEach(function(pre) {
        if (pre.closest('.code-block-wrapper')) {
            return;
        }

        const wrapper = document.createElement('div');
        wrapper.className = 'code-block-wrapper';

        pre.parentNode.insertBefore(wrapper, pre);
        wrapper.appendChild(pre);

        const copyButton = document.createElement('button');
        copyButton.type = 'button';
        copyButton.className = 'copy-code-button';
        copyButton.setAttribute('aria-label', 'Copy code');
        copyButton.innerHTML = 'Copy';

        copyButton.addEventListener('click', function() {
            const code = pre.querySelector('code');
            const text = code ? code.textContent : pre.textContent;

            if (navigator.clipboard) {
                navigator.clipboard.writeText(text).then(function() {
                    copyButton.innerHTML = 'Copied!';
                    copyButton.classList.add('copied');
                    setTimeout(function() {
                        copyButton.innerHTML = 'Copy';
                        copyButton.classList.remove('copied');
                    }, 2000);
                }).catch(function(err) {
                    fallbackCopy(text);
                });
            } else {
                fallbackCopy(text);
            }
        });

        wrapper.appendChild(copyButton);
    });

    function fallbackCopy(text) {
        const textarea = document.createElement('textarea');
        textarea.value = text;
        textarea.style.position = 'fixed';
        textarea.style.opacity = '0';
        document.body.appendChild(textarea);
        textarea.select();
        document.execCommand('copy');
        document.body.removeChild(textarea);
    }
});
