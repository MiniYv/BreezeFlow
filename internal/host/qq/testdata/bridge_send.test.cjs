'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const source = fs.readFileSync(process.argv[2], 'utf8');
const start = source.indexOf('function (chatType, peerUid, elements)', source.indexOf('sendMsg:'));
const end = source.indexOf('\n    mediaPath:', start);
assert.ok(start >= 0 && end > start, 'sendMsg adapter must exist');
let captured;
const send = vm.runInNewContext('(' + source.slice(start, end).trim().replace(/,$/, '') + ')', {
  Map, Object,
  msgs: () => ({sendMsg: (...args) => { captured = args; return 'native-result'; }}),
  peer: (chatType, peerUid) => ({chatType, peerUid}),
});
const text = Object.freeze({elementType: 1, textElement: Object.freeze({content: 'unchanged'})});
const paths = Object.freeze({'clip_0.png': 'E:/thumbnail.png'});
const video = Object.freeze({filePath: 'E:/clip.mp4', fileSize: '752263', thumbWidth: 480, thumbHeight: 876, thumbPath: paths});
const elem = Object.freeze({elementType: 5, videoElement: video});
assert.equal(send(1, 'peer', Object.freeze([text, elem])), 'native-result');
assert.equal(captured[0], '0');
assert.equal(captured[2][0], text);
assert.notEqual(captured[2][1], elem);
assert.ok(captured[2][1].videoElement.thumbPath instanceof Map);
assert.equal(captured[2][1].videoElement.thumbPath.get('clip_0.png'), 'E:/thumbnail.png');
assert.equal(captured[2][1].videoElement.fileSize, '752263');
assert.equal(captured[2][1].videoElement.thumbWidth, 480);
assert.equal(video.thumbPath, paths);
assert.ok(captured[3] instanceof Map);
const nativeMap = new Map([[0, 'thumb.png']]);
const nativeElem = {videoElement: {thumbPath: nativeMap}};
send(2, 'group', [nativeElem]);
assert.equal(captured[2][0], nativeElem);
for (const thumbPath of [null, undefined]) {
  const optional = {videoElement: {thumbPath}};
  send(1, 'peer', [optional]);
  assert.equal(captured[2][0], optional);
}
send(1, 'peer', [{videoElement: {thumbPath: {}}}]);
assert.equal(captured[2][0].videoElement.thumbPath.size, 0);
send(1, 'peer', undefined);
assert.equal(captured[2].length, 0);
console.log('native video Map adapter tests passed');
