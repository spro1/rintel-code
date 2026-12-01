# 기여하기

[English](CONTRIBUTING.md)

오타 수정부터 새 언어 추가까지 이슈와 풀 리퀘스트를 환영합니다. 이 문서는 개발 환경 준비, 변경이 지켜야 할 것, 병합 과정을
설명합니다.

## 기여 방법

- **틀린 답 신고.** 빠지거나 틀린 호출자, 잘못된 진단, 크래시. 긴 설명보다 문제를 보여 주는 가장 작은 코드가 훨씬 도움이
  됩니다. *Bug report* 템플릿을 쓰세요.
- **언어·프레임워크 요청.** *Language or framework* 템플릿에 그 패턴의 작은 예제를 붙여 주세요.
- **이슈 맡기.** [`good first issue`](https://github.com/spro1/rintel-code/labels/good%20first%20issue)는 작고 독립적인
  일이고, [`help wanted`](https://github.com/spro1/rintel-code/labels/help%20wanted)는 더 큰 일입니다. 두 사람이 같은 일을
  하지 않도록 이슈에 맡겠다고 남겨 주세요.
- **문서 개선.** 영어와 한국어 문서를 함께 맞춥니다. 한쪽만 고쳐도 괜찮으니 풀 리퀘스트에 적어 주시면 다른 사람이
  이어서 맞춥니다.
- **질문과 아이디어**는 [Discussions](https://github.com/spro1/rintel-code/discussions)에 남겨 주세요.

## 개발 환경

Go(`go.mod`의 버전)와 Node.js 18 이상이 필요합니다. 모든 언어의 테스트를 돌리려면 JDK 17 이상, Python 3.8 이상, 그리고
선택으로 .NET SDK도 필요합니다. 툴체인이 없는 언어의 테스트는 건너뛰므로 변경과 관련된 것만 설치해도 됩니다. 시스템별
설치 명령은 [docs/ko/install.md](docs/ko/install.md)에 있습니다.

```sh
git clone https://github.com/<you>/rintel-code && cd rintel-code
make build && ./rintel doctor   # ./rintel을 빌드하고 찾은 툴체인을 보여 줌
make test                       # go vet + go test ./...
```

실제 저장소에서 `./rintel stats`, `./rintel callers <이름>`, `./rintel report --open`으로 변경을 확인해 보세요.

## 변경을 보내기 전에

```sh
gofmt -l cmd   # 아무것도 출력하지 않아야 함
make test      # go vet + go test
make vuln      # govulncheck가 "No vulnerabilities found."를 출력해야 함
make notices   # 의존성을 바꿨을 때만. THIRD_PARTY_NOTICES가 오래되면 CI가 실패
```

바꾼 부분의 테스트를 추가해 주세요. 대부분의 테스트는 `cmd/rintel/testdata/`의 fixture를 스캔하고 인덱스를 조회하므로,
보통 fixture에 몇 줄, 엣지나 심볼에 대한 단언 하나면 됩니다.

## 변경이 지켜야 할 것

- **증분 스캔 = 전체 스캔.** 어떤 수정 뒤에도 증분 스캔 결과는 전체 스캔과 같아야 합니다. 언어마다 `equalAfter` 테스트가
  이를 확인하며, 새 종류의 관계를 추가하면 그곳에 단계를 추가하세요.
- **분석 대상 저장소의 어떤 것도 실행하지 않고, 아무것도 내려받지 않습니다.** 빌드 도구, 패키지 스크립트, 분석 코드의
  import 모두 금지입니다. 전체 목록은 [SECURITY.md](SECURITY.md)에 있습니다.
- **사실과 추정을 구분합니다.** 언어 자체의 해석으로 확정되지 않은 관계는 `heuristic`이고 규칙 이름을 남깁니다. 해석하지
  못한 곳은 버리지 않고 이유와 함께 unresolved로 기록합니다.
- **ID는 안정적입니다.** 심볼 ID는 어느 어댑터가 만들었든 같아야 합니다(예: JDK가 있든 없든 Java). 기준선, 링크, 에이전트가
  ID를 보관하기 때문입니다.
- **의존성**은 표준 라이브러리로 안 될 때만, 알려진 취약점이 없는 버전으로 추가합니다.

## 구조

| 경로 | 내용 |
|---|---|
| `cmd/rintel/` | CLI, 스캐너, SQLite 인덱스, 조회, 지표, 진단, MCP 서버, 보고서 |
| `cmd/rintel/goadapter.go` | Go 어댑터 (프로세스 내, `go/types`) |
| `cmd/rintel/adapter/` | 별도 프로세스로 도는 어댑터: Java(`Adapter.java`), TypeScript(`ts-adapter.js`), Python(`py_adapter.py`), Kotlin·C# 컴파일러 단계, 내장 TypeScript·tree-sitter 압축 파일 |
| `cmd/rintel/adapter/tree-adapter.js` | 구문 수준 언어가 공유하는 tree-sitter 리더 |
| `cmd/rintel/adapter/tree/<lang>.js` | 언어별 모듈: 문법에서 선언, 호출, 제어 흐름이 어떻게 생겼는지 |
| `cmd/rintel/testdata/` | 언어별 작은 fixture 저장소 |
| `docs/` | 가이드(영어, `docs/ko/` 한국어)와 GitHub Pages로 서비스되는 웹사이트 |
| `skills/`, `.claude-plugin/`, `hooks/` | Claude Code 플러그인 |

모든 어댑터는 같은 JSON Lines IR(심볼, 참조, 해석하지 못한 곳, 파일 지표)을 출력하고, Go 코어는 어떤 언어도 알지
못합니다. 어댑터와 내장된 서드파티 코드는 [cmd/rintel/adapter/README.md](cmd/rintel/adapter/README.md)에 설명돼 있습니다.

## 언어 추가하기

tree-sitter 문법이 있는 언어는 대부분 파일 하나로 됩니다.

1. 문법 번들: 문법 npm 패키지의 `.wasm`을 `tree-sitter-0.27.2.tar.gz`의 `grammars/`에, 라이선스를 `licenses/`에 넣고,
   패키지와 tarball 해시를 `manifest.json`, `NOTICE`, `cmd/rintel/adapter/README.md` 표에 적습니다. MIT 등 관대한
   라이선스여야 하고 web-tree-sitter 0.27에서 로드돼야 합니다.
2. `cmd/rintel/adapter/tree/<lang>.js` 작성. `kotlin.js`가 기준 구현입니다. `declare`(클래스, 함수, 필드), `call`,
   `block`, `control`은 필수이고 나머지는 선택 훅입니다. 노드는 `===`가 아니라 `.id`로 비교하세요.
3. `scan.go`(`analyzedLanguages`)와 `adapters.go`(`family`)에서 확장자를 `tree` 계열로 연결합니다.
4. fixture `cmd/rintel/testdata/<x>demo/`(패키지 두 개, 인터페이스와 구현, 생성자 호출, 패키지 간 호출, 분기와 반복이 있는
   메서드 하나)와 핵심 엣지의 근거 수준, 메서드 하나의 복잡도, 흐름 하나의 시작을 확인하는 `cmd/rintel/tree_<lang>_test.go`를
   추가합니다.
5. 실제 오픈소스 프로젝트 두세 개에서 `rintel stats`로 측정하고 그 수치를 풀 리퀘스트에 적습니다.

## 풀 리퀘스트

- 풀 리퀘스트 하나에 주제 하나. 작을수록 빨리 리뷰됩니다.
- CI(`.github/workflows/ci.yml`)가 통과해야 합니다: vet, 모든 툴체인으로 테스트, govulncheck, 서드파티 고지.
- 커밋 메시지는 사용자에게 무엇이 바뀌는지를 명령형 한 문장(영어)으로 씁니다. 예: "Resolve Kotlin calls with the Kotlin
  compiler from the cache". 이유가 분명하지 않으면 본문에 적습니다.
- 사용자가 알아챌 변경이면 `CHANGELOG.md`의 *Unreleased*에 한 줄 추가합니다.
- 의도적인 단순화는 한계와 교체 시점을 적은 `shortcut:` 주석으로 표시합니다.
- 풀 리퀘스트를 보내면 기여물이 [Apache License 2.0](LICENSE)으로 배포되는 데 동의하는 것으로 봅니다.

## 릴리스

메인테이너가 태그를 푸시하면 릴리스됩니다: `git tag v0.x.y && git push origin v0.x.y`. `release` 워크플로가 태그된 커밋을
테스트하고, `make dist`로 시스템별 압축 파일을 만들어 SHA-256 합계와 함께 게시합니다.

## 행동 강령

친절하게, 선의를 전제로 대해 주세요. [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)를 참고하세요. 보안 문제는 공개 이슈가
아니라 [SECURITY.md](SECURITY.md)에 적힌 대로 비공개로 신고해 주세요.
