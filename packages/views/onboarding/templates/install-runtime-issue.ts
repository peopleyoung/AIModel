export const INSTALL_RUNTIME_ISSUE_TITLE = {
  en: "Connect a runtime to start with AIModel Assistant",
  zh: "连接执行引擎，开始使用 AIModel 智能体协作",
  ko: "런타임을 연결하고 AIModel 시작하기",
  ja: "ランタイムを接続して AIModel を始める",
} as const;

const en = `Welcome to AIModel.

Agents need a runtime before they can execute work. You can still use AIModel as an issue-driven workspace while you connect one.

## Try AIModel first

Before the runtime is ready, you can:

1. Create a project for your current work.
2. Create a few issues and move them across backlog, todo, in_progress, and done.
3. Add priorities, labels, comments, and subscriptions.
4. Use Inbox to track assignments and mentions.

Once a runtime is connected, specialist agents can collaborate directly on these issues.`;

const zh = `欢迎使用 AIModel。

智能体需要连接执行引擎后才能自动处理工单。在引擎就绪之前，你可以先在 AIModel 中创建项目与工单。

## 先体验工单协作

1. 为当前业务创建一个项目。
2. 新建工单并在待办、进行中、待审核与已完成状态之间流转。
3. 给工单补充优先级、标签、评论与关注人。
4. 在收件箱中追踪分配给你的工单和 @提及。

连接 AIModel 智能引擎后，专业智能体即可直接在工单线程中协同推进任务。`;

const ko = `AIModel에 오신 것을 환영합니다.

에이전트가 작업을 실행하려면 런타임이 연결되어 있어야 합니다. 런타임이 준비되기 전에도 AIModel에서 이슈와 프로젝트를 먼저 구성할 수 있습니다.

## 먼저 AIModel 살펴보기

1. 현재 업무를 위한 프로젝트를 생성합니다.
2. 이슈를 만들고 backlog, todo, in_progress, done 상태로 이동해 봅니다.
3. 우선순위, 라벨, 댓글 및 구독을 추가합니다.
4. 받은편지함에서 담당 이슈와 멘션을 확인합니다.`;

const ja = `AIModel へようこそ。

エージェントが作業を実行するにはランタイムの接続が必要です。ランタイムの準備前でも、AIModel で課題やプロジェクトを先に整理できます。

## まず AIModel を使ってみる

1. 現在の業務向けのプロジェクトを作成する。
2. 課題をいくつか作成し、backlog・todo・in_progress・done 間で移動する。
3. 優先度・ラベル・コメント・購読を設定する。
4. 受信トレイで担当課題やメンションを確認する。`;

export const INSTALL_RUNTIME_ISSUE_BODY = { en, zh, ko, ja } as const;
