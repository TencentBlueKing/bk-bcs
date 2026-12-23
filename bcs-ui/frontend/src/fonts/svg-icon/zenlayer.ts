// Official Zenlayer brand icon SVG (source: https://www.zenlayer.com/wp-content/uploads/2024/03/Icon-Blue.svg).
// Registered as a standalone SVG symbol so upstream iconcool.js updates will not overwrite or conflict with it.
const ZENLAYER_SYMBOL_ID = 'bcs-icon-color-zenlayer';

const ZENLAYER_SVG_SPRITE = [
  '<svg xmlns="http://www.w3.org/2000/svg" aria-hidden="true" data-name="bk-bcs-zenlayer-color"',
  ' style="position:absolute;width:0;height:0;visibility:hidden">',
  '<defs>',
  '<linearGradient id="bcs-zenlayer-grad-1" gradientUnits="userSpaceOnUse"',
  ' x1="1.67" y1="19.9122" x2="28.86" y2="8.9822" gradientTransform="matrix(1 0 0 -1 0 32)">',
  '<stop offset="0" stop-color="#1DBFFF"/>',
  '<stop offset="1" stop-color="#1EA0F3"/>',
  '</linearGradient>',
  '<linearGradient id="bcs-zenlayer-grad-2" gradientUnits="userSpaceOnUse"',
  ' x1="1.0254" y1="21.1328" x2="23.9885" y2="12.3155" gradientTransform="matrix(1 0 0 -1 0 32)">',
  '<stop offset="0" stop-color="#2BCDFD"/>',
  '<stop offset="1" stop-color="#87E6FF"/>',
  '</linearGradient>',
  '<linearGradient id="bcs-zenlayer-grad-3" gradientUnits="userSpaceOnUse"',
  ' x1="5.8733" y1="27.2293" x2="32.0433" y2="9.2493" gradientTransform="matrix(1 0 0 -1 0 32)">',
  '<stop offset="0" stop-color="#32B4F8"/>',
  '<stop offset="1" stop-color="#1073D8"/>',
  '</linearGradient>',
  '</defs>',
  `<symbol id="${ZENLAYER_SYMBOL_ID}" viewBox="-2 -2 36 36">`,
  '<path fill="url(#bcs-zenlayer-grad-1)" d="M19.3,3.9c-1-0.4-2.1-0.7-3.3-0.7h-0.4h-0.2',
  'C9.8,3.2,5.2,7.8,5.2,13.4c0,1.2,0.2,2.5,0.7,3.6c0-0.2,0-0.3,0-0.5c0-5.2,4.2-9.4,9.4-9.4',
  's9.4,4.2,9.4,9.4c0,0.5,0,1.1-0.1,1.6c0,0.3-0.1,0.6-0.2,0.9c-0.3,1-0.7,2-1.3,2.9',
  'c-3.6,5.8-11.3,7.6-17.1,4c-3.7-2.2-5.9-6.1-6-10.4v0.4c0,8.8,7.2,16,16,16c2,0,3.9-0.4,5.8-1.1',
  'c7.1-4,9.6-13,5.6-20.1C25.6,7.5,22.7,5.1,19.3,3.9z"/>',
  '<path fill="url(#bcs-zenlayer-grad-2)" d="M15.3,25.9c-5,0-9.1-3.9-9.4-8.9',
  'c-0.4-1.1-0.7-2.4-0.7-3.6c0-5.6,4.6-10.2,10.2-10.2l0,0h0.2H16h-0.5c-0.4,0-0.8,0-1.2,0',
  'c-6.4,0-11.6,3.6-13.9,9.2c0,0-0.1,0.2-0.1,0.4C0.1,13.6,0,14.4,0,15.2v0.3',
  'c0.1,6.9,5.8,12.4,12.7,12.3c4.3-0.1,8.2-2.3,10.4-5.9C21.4,24.4,18.3,25.9,15.3,25.9z"/>',
  '<path fill="url(#bcs-zenlayer-grad-3)" d="M16,0C9.3,0,3.3,4.1,1,10.4',
  'c-0.3,0.8-0.6,1.6-0.7,2.4c0-0.1,0.1-0.4,0.1-0.4c2.3-5.6,7.8-9.3,13.9-9.2c0.4,0,0.8,0,1.2,0',
  'H16c1.1,0.1,2.2,0.3,3.2,0.7c7.7,2.6,11.9,11,9.3,18.7c-1.2,3.4-3.6,6.3-6.7,8.1',
  'C30,27.5,33.9,18.2,30.6,10C28.2,4,22.4,0.1,16,0z"/>',
  '</symbol>',
  '</svg>',
].join('');

function registerZenlayerSvgSymbol() {
  if (typeof document === 'undefined' || document.getElementById(ZENLAYER_SYMBOL_ID)) {
    return;
  }
  const inject = () => {
    if (!document.body || document.getElementById(ZENLAYER_SYMBOL_ID)) {
      return;
    }
    document.body.insertAdjacentHTML('afterbegin', ZENLAYER_SVG_SPRITE);
  };
  if (document.body) {
    inject();
  } else {
    document.addEventListener('DOMContentLoaded', inject, { once: true });
  }
}

registerZenlayerSvgSymbol();
