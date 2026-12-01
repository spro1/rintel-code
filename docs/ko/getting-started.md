# 시작하기

설치부터 첫 답을 얻기까지 10분이면 됩니다. 예시는
[spring-petclinic](https://github.com/spring-projects/spring-petclinic)을 쓰지만, rintel이 읽는 언어(Java, Go,
TypeScript/JavaScript, Python, Kotlin, C#, Rust, Ruby, PHP, C, C++, Scala)의 저장소라면 똑같이 동작합니다.

[English](../getting-started.md) · [전체 가이드](../README.md)

## 1. 설치하고 PC 점검하기

[릴리스 페이지](https://github.com/spro1/rintel-code/releases/latest)에서 자기 시스템용 압축 파일을 받아 `rintel`을
`PATH`에 둡니다(시스템별 명령은 [설치](install.md)에 있습니다). Go가 있으면
`go install github.com/spro1/rintel-code/cmd/rintel@latest`도 됩니다. 그다음:

```sh
rintel doctor
```

`rintel doctor`는 이 PC에서 어떤 언어를 분석할 수 있는지 알려 주고, 없는 것은 설치 명령까지 보여 줍니다. 요약하면 rintel에
필요한 것은 Node.js 하나입니다. 그것만으로 모든 언어를 분석하며, 툴체인이 없는 Java, Go, Python은 구문으로 읽습니다. JDK,
Go 툴체인, `python3`, .NET SDK가 있으면 그 언어의 분석이 깊어집니다. 언어별 안내는 [설치](install.md)에 있습니다.

## 2. 분석이 얼마나 볼 수 있는지 확인하기

```
$ cd spring-petclinic
$ rintel stats
스캔              #1 · 500158f · 파일 50개 · 심볼 364개 · 엔드포인트 17개
호출 해석률       100.0%  (호출 1707건 중 1707건)
미해석            -
관계              declared 17 · heuristic 4 · resolved 2637
언어              java 50개
클래스패스        JAR 38개
```

첫 명령이 저장소를 스캔합니다. 그다음부터는 바뀐 파일만 다시 읽습니다.

가장 먼저 볼 숫자는 **호출 해석률**입니다. 낮으면 `stats`가 이 PC에 없는 라이브러리 이름을 알려 줍니다. rintel은
아무것도 내려받지 않으므로, 프로젝트를 한 번 빌드(`./gradlew build`, `mvn package`, `npm install`,
`go mod download`)한 뒤 `rintel stats`를 다시 실행하세요.

## 3. 누가 호출하는지 물어보기

```
$ rintel callers OwnerRepository.findById
OwnerRepository.findById(Integer)             owner/OwnerRepository.java:60
  ← OwnerController.findOwner(Integer)        owner/OwnerController.java:67
  ← OwnerController.showOwner(int)            owner/OwnerController.java:181
  ← PetController.findOwner(int)              owner/PetController.java:69
  ← PetController.findPet(int,Integer)        owner/PetController.java:83
  ← VisitController.loadPetWithVisit(int,int,Map)   owner/VisitController.java:66
  ...
```

- 정확한 이름을 모르면 `rintel find Owner`로 클래스·메서드·필드를 검색합니다.
- `rintel refs Owner`는 호출뿐 아니라 타입이나 필드를 언급하는 모든 곳을 보여 줍니다.
- `rintel callees <심볼>`은 반대 방향입니다.
- `--depth 2`는 호출자의 호출자까지 따라갑니다.

`~추정` 표시가 붙은 줄은 추정이며(예: 주입 지점에 맞는 Spring 빈이 여럿) 사용한 규칙 이름이 함께 나옵니다. 표시가
없는 줄은 코드에서 읽은 사실입니다.

## 4. 보고서 열기

```sh
rintel report --open
```

패키지 그래프, 지표, 탐색할 수 있는 구조 화면, 엔드포인트, 점검 결과가 HTML 파일 하나에 들어 있습니다. 서버도
네트워크도 필요 없습니다.

- **개요**는 기술부채 등급부터 보여 줍니다. 점검에서 나온 것을 고치는 시간을 코드를 새로 쓰는 시간과 비교하고, 부채가
  몰린 클래스를 알려 줍니다.
- **구조 → 제어 흐름**은 메서드를 순서도로 그려서, 긴 메서드를 열기 전에 흐름부터 볼 수 있습니다.

![개요: 기술부채 등급과 구성, 저장소 규모](../img/overview.png)

## 5. 점검 돌리기

```
$ rintel check
high-coupling  3  Class coupled to many others
  수정: 의존하는 클래스를 줄이세요. 인터페이스를 사이에 두거나 동작을 데이터가 있는 쪽으로 옮기세요.
  model/NamedEntity.java:30  NamedEntity is coupled to 18 classes (limit 14)
  ...
규칙 23개: 통과 19개 · 경고 9건 · 참고(후보) 4건
기술부채(저장소 전체): 2.9% · 등급 S · 고치는 데 1.7일, 새로 쓰는 데 57.6일
```

규칙마다 발견한 것을 어떻게 고치는지 함께 출력합니다. `rintel check --category security`는 보안 규칙만 보여 줍니다.

마지막 줄은 저장소 전체의 등급입니다: S 3% 미만, A 5% 미만, B 10% 미만, C 20% 미만, 그 이상은 D. `--format json`의
`debt.hotspots`가 먼저 손댈 메서드와 클래스를 알려 줍니다.

## 다음

- [변경 검토](code-review.md): 변경이 미치는 범위와 돌릴 테스트
- [CI에서 쓰기](ci.md): 품질·보안 게이트
- [Claude Code에서 쓰기](claude-code.md): 스킬과 MCP 서버
