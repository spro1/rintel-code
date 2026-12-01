# rintel 설치와 언어별 준비물

[English](../install.md)

rintel은 실행 파일 하나입니다. **그 밖에 꼭 필요한 것은 Node.js 하나**이고, rintel과 Node.js만 있으면 지원하는 모든 언어를
분석합니다. 언어별 툴체인을 설치하면 그 언어의 분석이 깊어집니다(호출을 구문으로 읽는 대신 그 언어의 컴파일러로
해석). 평소 작업하는 언어의 툴체인은 설치해 두는 것이 좋습니다. 개발 PC라면 대개 이미 설치돼 있습니다.

`rintel doctor`가 이 모두를 점검하고, 빠진 것의 설치 명령을 알려 줍니다.

## 1. rintel

**릴리스 바이너리** (Go 불필요). [릴리스 페이지](https://github.com/spro1/rintel-code/releases/latest)에서 자기 시스템용
압축 파일을 받아 `rintel`을 `PATH`에 둡니다.

```sh
# macOS (Apple 실리콘: darwin_arm64, 인텔: darwin_amd64), Linux (linux_amd64, linux_arm64)
curl -LO https://github.com/spro1/rintel-code/releases/latest/download/rintel_darwin_arm64.tar.gz
curl -LO https://github.com/spro1/rintel-code/releases/latest/download/checksums.txt
shasum -a 256 -c checksums.txt --ignore-missing     # Linux: sha256sum -c checksums.txt --ignore-missing
tar xzf rintel_darwin_arm64.tar.gz
sudo mv rintel_darwin_arm64/rintel /usr/local/bin/   # 또는 PATH에 있는 아무 폴더, 예: ~/.local/bin
```

Windows는 `rintel_windows_amd64.zip`(또는 `_arm64`)을 받아 압축을 풀고, `rintel.exe`가 있는 폴더를 `PATH`에 추가합니다
(설정 → 시스템 → 정보 → 고급 시스템 설정 → 환경 변수).

macOS에서 브라우저로 받은 바이너리는 격리 표시가 붙어 처음 실행할 때 막힙니다("개발자를 확인할 수 없기 때문에 열 수
없습니다"). 위처럼 `curl`로 받으면 생기지 않고, 이미 막혔다면 `xattr -d com.apple.quarantine /usr/local/bin/rintel`을 한 번
실행합니다.

**Go로 설치** (1.27.4 이상): `go install github.com/spro1/rintel-code/cmd/rintel@latest` → `$(go env GOPATH)/bin`에 설치됩니다.

**소스에서 빌드**: `git clone https://github.com/spro1/rintel-code && cd rintel-code && make build`.

확인: `rintel version`.

## 2. Node.js: 유일한 필수 요소

Node.js 18 이상이 내장 TypeScript 컴파일러와 내장 tree-sitter 파서를 실행합니다.

| macOS | Debian, Ubuntu | Fedora, RHEL | Windows |
|---|---|---|---|
| `brew install node` | `sudo apt install nodejs` | `sudo dnf install nodejs` | `winget install OpenJS.NodeJS.LTS` |

오래된 배포판은 18보다 낮은 Node.js를 줄 수 있습니다(`node --version`). 그럴 때는 [nodejs.org](https://nodejs.org)나
`nvm` 같은 버전 관리자로 현재 LTS를 설치합니다.

## 3. 언어별

각 행은 rintel이 그 언어를 무엇으로 읽는지, 무엇이 있으면 더 깊어지는지입니다. "구문"은 선언, 지표, 제어 흐름, 보안
규칙, 대부분의 호출이며 참조마다 근거 수준이 표시됩니다. "컴파일러"는 호출, 오버로드, 인터페이스, 필드 사용을 그 언어의
컴파일러로 해석하는 수준입니다.

| 언어 | Node.js만 있을 때 | 더 깊게 하려면 | 설치 |
|---|---|---|---|
| Java | 구문 | `javac`가 있는 **JDK 17+**: 컴파일러 수준 | [Java](#java) |
| Kotlin | 구문 | JDK와 Gradle·Maven 캐시의 Kotlin 컴파일러: 컴파일러 수준 | [Kotlin](#kotlin) |
| Go | 구문 | **Go 툴체인**: 컴파일러 수준 | [Go](#go) |
| TypeScript, JavaScript, Vue | 컴파일러 (내장 TypeScript) | 없음 | — |
| Python | 구문 | **python3** 3.8+: Python 자체 파서, import·`self` 해석 | [Python](#python) |
| C# | 구문 | **.NET SDK**: 컴파일러 수준 (Roslyn) | [C#](#c) |
| Rust, Ruby, PHP, C, C++, Scala | 구문 | 없음 | — |

### Java

| macOS | Debian, Ubuntu | Fedora, RHEL | Windows |
|---|---|---|---|
| `brew install openjdk@21` | `sudo apt install openjdk-21-jdk` | `sudo dnf install java-21-openjdk-devel` | `winget install EclipseAdoptium.Temurin.21.JDK` |

확인: `javac -version`이 17 이상. JRE만으로는 안 됩니다(`javac`가 없음). Homebrew는 `brew info openjdk@21`이 macOS가
찾을 수 있게 하는 `ln -sfn` 한 줄을 알려 줍니다.

라이브러리 호출(Spring, JPA 등)은 프로젝트를 Gradle이나 Maven으로 한 번 빌드해 라이브러리가 `~/.gradle`이나 `~/.m2`에
있으면 해석됩니다. rintel은 그 캐시를 읽기만 하고 빌드를 실행하지 않습니다.

### Kotlin

Kotlin은 Node.js만으로 구문 수준으로 읽습니다. 컴파일러 수준은 Gradle이나 Maven이 이미 받아 둔 Kotlin 컴파일러를
씁니다. Kotlin 프로젝트를 한 번 빌드하고(`./gradlew build` 또는 `mvn compile`), 위의 JDK가 있으면 됩니다. rintel이 직접
내려받는 것은 없고, `rintel doctor`가 찾은 컴파일러를 알려 줍니다.

### Go

| macOS | Debian, Ubuntu | Fedora, RHEL | Windows |
|---|---|---|---|
| `brew install go` | `sudo apt install golang-go` | `sudo dnf install golang` | `winget install GoLang.Go` |

배포판 패키지는 버전이 늦을 수 있습니다. 최신 버전은 [go.dev/dl](https://go.dev/dl)에 있습니다. 확인: `go version`.
의존 모듈로의 호출은 모듈 캐시에 있을 때 해석됩니다(프로젝트에서 `go mod download`).

### Python

| macOS | Debian, Ubuntu | Fedora, RHEL | Windows |
|---|---|---|---|
| `brew install python` | `sudo apt install python3` | `sudo dnf install python3` | `winget install Python.Python.3.12` |

확인: `python3 --version`이 3.8 이상. Windows에서 `python3`가 Microsoft Store를 연다면 설정에서 Python의 "앱 실행 별칭"을
끄거나, [python.org](https://python.org) 설치 프로그램으로 "Add to PATH"를 켜고 설치합니다. rintel은 Python을 격리
모드(`-I`)로 파싱에만 쓰며, 프로젝트의 코드는 import하지 않습니다.

### C#

| macOS | Debian, Ubuntu | Fedora, RHEL | Windows |
|---|---|---|---|
| `brew install --cask dotnet-sdk` | `sudo apt install dotnet-sdk-8.0` | `sudo dnf install dotnet-sdk-8.0` | `winget install Microsoft.DotNet.SDK.8` |

확인: `dotnet --list-sdks`. Homebrew cask는 비밀번호를 묻기 때문에 직접 연 터미널에서 실행하세요. 패키지 호출은
`dotnet restore`(또는 빌드)로 패키지가 NuGet 캐시에 들어간 뒤 해석됩니다.

## 4. 점검

```sh
rintel doctor
```

도구별 상태, 언어마다 컴파일러 수준인지·구문만인지·불가인지, 빠진 것의 이 시스템용 설치 명령을 보여 줍니다. 스캔도
경고로 같은 내용을 알려 줍니다(예: "Java files were read from syntax only: no JDK with javac on PATH").

## 삭제

`rintel` 실행 파일, 분석한 저장소마다 생긴 `.ri/` 폴더, rintel 캐시(풀어 두거나 컴파일한 어댑터)를 지웁니다. 캐시 위치:
macOS `~/Library/Caches/rintel`, Linux `~/.cache/rintel`, Windows `%LocalAppData%\rintel`.
