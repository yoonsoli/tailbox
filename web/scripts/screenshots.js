// Screenshot tour against `npm run dev:mock -- --port 5199`, from a freshly started mock.
// Run with the Playwright MCP tool browser_run_code_unsafe, filename: web/scripts/screenshots.js.
// Paths are relative to the repo root. Upload inputs come from /tmp/tailbox-upload (see the end).
async page => {
  const base = 'http://127.0.0.1:5199/';
  const out = name => `web/screenshots/${name}.png`;
  const shot = name => page.screenshot({path: out(name)});
  const wait = ms => page.waitForTimeout(ms);
  const checks = {};

  await page.setViewportSize({width: 1000, height: 680});
  await page.emulateMedia({colorScheme: 'light'});
  await page.goto(`${base}?empty=1#/`);
  await wait(1200);
  await shot('console-empty');

  await page.goto(`${base}#/`);
  await wait(1500);
  await shot('console-home-light');
  await page.emulateMedia({colorScheme: 'dark'});
  await wait(400);
  await shot('console-home-dark');
  await page.getByRole('heading', {name: '공동 연구'}).scrollIntoViewIfNeeded();
  await wait(300);
  await shot('console-home-dark-attention');
  await page.getByRole('heading', {name: '발표 자료'}).scrollIntoViewIfNeeded();
  await wait(300);
  await shot('console-home-dark-bottom');
  await page.emulateMedia({colorScheme: 'light'});

  await page.getByRole('heading', {name: '연구실 서버'}).scrollIntoViewIfNeeded();
  await page.getByText('동기화하지 못한 파일 2개').click();
  await page.getByText('충돌 사본 2개').click();
  await wait(400);
  await shot('console-home-expanded');

  await page.getByRole('button', {name: '논문 자료 메뉴'}).click();
  await wait(300);
  await shot('console-drive-menu');
  await page.getByRole('menuitem', {name: /속도 측정/}).click();
  await wait(700);
  await shot('console-speedtest-running');
  await wait(2700);
  await shot('console-speedtest-relay');
  await page.getByRole('button', {name: '닫기', exact: true}).last().click();
  await page.getByRole('button', {name: '연구실 서버 메뉴'}).click();
  await page.getByRole('menuitem', {name: /속도 측정/}).click();
  await wait(3400);
  await shot('console-speedtest-direct');
  await page.getByRole('button', {name: '닫기', exact: true}).last().click();
  await page.getByRole('button', {name: '발표 자료 메뉴'}).click();
  await page.getByRole('menuitem', {name: /연결 해제/}).click();
  await wait(400);
  await shot('console-disconnect-confirm');
  await page.getByRole('button', {name: '취소'}).click();

  await page.goto(`${base}?tsoff=1#/`);
  await wait(1200);
  await shot('console-tailscale-off');

  await page.goto(`${base}#/add`);
  await wait(1500);
  await shot('wizard-1-choose');
  await page.getByText('내 다른 컴퓨터 (TailBox 공유)', {exact: true}).click();
  await wait(300);
  await shot('wizard-1-mac');
  await page.getByText('연구실 서버 (SSH)', {exact: true}).click();
  await page.getByText('직접 입력', {exact: true}).click();
  await wait(300);
  await page.getByRole('heading', {name: '찾은 서버'}).scrollIntoViewIfNeeded();
  await shot('wizard-1-manual');
  await page.getByText('gpu-old', {exact: true}).click();
  await page.getByRole('button', {name: '다음'}).click();
  await wait(700);
  await shot('wizard-2-checking');
  await wait(2600);
  await shot('wizard-2-ssh-failed');
  const pw = page.getByRole('textbox', {name: '비밀번호'});
  await pw.fill('wrong');
  await page.getByRole('button', {name: '키 설치하고 다시 확인'}).click();
  await wait(2200);
  await shot('wizard-2-key-wrong-password');
  await pw.fill('correct-horse');
  await pw.press('Enter');
  await wait(5200);
  await shot('wizard-2-key-installed-ok');
  checks.keyInstallUnblocksNext = await page.getByRole('button', {name: '다음'}).isEnabled();

  await page.goto(`${base}#/`);
  await page.goto(`${base}#/add`);
  await wait(1500);
  await page.getByRole('button', {name: '다음'}).click();
  await wait(3000);
  await shot('wizard-2-ok');
  await page.getByRole('button', {name: '다음'}).click();
  await wait(1500);
  await shot('wizard-3-folder');
  await page.getByRole('button', {name: '상위 폴더'}).click();
  await wait(400);
  await page.getByText('datasets', {exact: true}).click();
  await wait(1600);
  await shot('wizard-3-folder-large');
  await page.getByRole('button', {name: '다른 폴더 고르기…'}).scrollIntoViewIfNeeded();
  await wait(300);
  await shot('wizard-3-folder-local');
  await page.getByRole('button', {name: '상위 폴더'}).click();
  await wait(400);
  await page.getByText('drive', {exact: true}).click();
  await wait(1200);
  await page.getByRole('textbox', {name: '드라이브 이름'}).fill('연구실 서버 2');
  await page.getByRole('button', {name: '동기화 시작'}).click();
  await wait(1000);
  await shot('wizard-4-done');
  await page.getByRole('button', {name: '드라이브 목록으로'}).click();
  await wait(3000);
  await shot('console-home-after-add');
  checks.newDriveListed = await page.getByRole('heading', {name: '연구실 서버 2'}).isVisible();

  await page.goto(`${base}#/share`);
  await wait(1200);
  await shot('share-off');
  await page.getByRole('switch', {name: '공유 켜기'}).click();
  await wait(2200);
  await shot('share-on-qr');
  await page.emulateMedia({colorScheme: 'dark'});
  await wait(300);
  await shot('share-on-qr-dark');
  await page.emulateMedia({colorScheme: 'light'});
  await page.goto(`${base}#/log`);
  await wait(3000);
  await shot('log');

  await page.setViewportSize({width: 390, height: 844});
  await page.goto(`${base}?mode=files#/`);
  await wait(1200);
  await shot('files-mobile-list');
  await page.locator('input[type=file]').setInputFiles([
    '/tmp/tailbox-upload/실험데이터_원본.bin',
    '/tmp/tailbox-upload/회의_녹음.m4a',
    '/tmp/tailbox-upload/메모.txt',
  ]);
  await wait(2200);
  await shot('files-mobile-uploading');
  await wait(8500);
  await shot('files-mobile-uploaded');
  checks.uploaded = await page.getByText('실험데이터_원본.bin', {exact: true}).last().isVisible();
  await page.locator('input[type=file]').setInputFiles(['/tmp/tailbox-upload/메모.txt']);
  await wait(1500);
  checks.duplicateKeptBoth = await page.getByText('메모 (2).txt', {exact: true}).last().isVisible();

  await page.getByRole('button', {name: '연구노트.md 메뉴'}).click();
  await wait(300);
  await shot('files-mobile-menu');
  await page.getByRole('menuitem', {name: /이름 바꾸기/}).click();
  const nameBox = page.getByRole('textbox', {name: '이름'});
  await nameBox.fill('회의록_11월.txt');
  await page.getByRole('button', {name: '바꾸기', exact: true}).click();
  await wait(300);
  await shot('files-mobile-rename-dialog');
  await nameBox.fill('연구노트_최종.md');
  await page.getByRole('button', {name: '바꾸기', exact: true}).click();
  await wait(800);
  checks.renamed = await page.getByText('연구노트_최종.md', {exact: true}).isVisible();

  await page.getByRole('button', {name: '메모 (2).txt 메뉴'}).click();
  await page.getByRole('menuitem', {name: /삭제/}).click();
  await wait(300);
  await shot('files-mobile-delete-confirm');
  await page.getByRole('button', {name: '삭제', exact: true}).click();
  await wait(5000);
  checks.deleted = (await page.getByText('메모 (2).txt', {exact: true}).count()) === 0;

  await page.getByRole('button', {name: '새 폴더'}).click();
  await nameBox.fill('학회 자료');
  await nameBox.press('Enter');
  await wait(800);
  checks.mkdir = await page.getByText('학회 자료', {exact: true}).isVisible();

  await page.getByText('사진', {exact: true}).click();
  await wait(800);
  await shot('files-mobile-folder');
  await page.getByText('연구실_회식.jpg', {exact: true}).click();
  await wait(1200);
  await shot('files-mobile-preview');
  await page.keyboard.press('Escape');

  await page.emulateMedia({colorScheme: 'dark'});
  await page.goto(`${base}?mode=files#/`);
  await wait(1200);
  await shot('files-mobile-dark');
  await page.emulateMedia({colorScheme: 'light'});

  await page.setViewportSize({width: 1280, height: 800});
  await page.goto(`${base}?mode=files#/`);
  await wait(1200);
  await shot('files-desktop');
  await page.locator('input[type=file]').setInputFiles(['/tmp/tailbox-upload/실험데이터_원본.bin']);
  await wait(2500);
  await shot('files-desktop-uploading');
  await wait(8000);

  return checks;
}
