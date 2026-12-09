# 0003: コミット後のジョブ投入が失敗したときの扱い

## 状況

`NoteService.Create`（と `Update`・`Delete`）は、書き込みを `TxRunner.Run` でコミットした**後**に `index_note` を投入する（[jobs-cron.md「投入」](../agents/jobs-cron.md#投入)、`txenqueue` が検査）。トランザクションの中で投入すると、`40001` の再試行のたびに重複して送られ、ロールバックされた試行の分まで送られるため。

その結果、「note はコミット済みだが `Enqueue` が失敗した」状態がありうる（SQS の一時的な障害、権限の設定漏れ、未登録のジョブ）。このテンプレートには outbox（投入予定をトランザクション内で DB に書き、別の処理が送る仕組み）は無い。

## 決定

**`Enqueue` の失敗は呼び出し元に返さない。ERROR でログに出し、書き込みは成功として返す**（`service/note_index.go` の `enqueueIndex`）。

- ログ：`job not enqueued after commit: ...`、属性 `job=index_note`・`note_id=<ID>`・`error`、投入したリクエストの `request_id` 付き。アラームはこのメッセージに掛ける。
- API クライアントから見ると：`POST /notes` は 201、`PUT` は 200、`DELETE` は 204 のまま。**note 本体は常に正しい**。派生データ（`note_index` の行）だけが、欠けるか古いまま残る。
- 回復：同じ note への次の書き込み（`PUT`・`DELETE`）が投入し直すので自然に追いつく。すぐ直すなら `go run ./cmd/worker index_note '{"note_id":"<ID>"}'`（ローカル）か、同じ本文を SQS キューに送る。ジョブは冪等で、現在の note から計算し直すので何度流してもよい。
- テスト：`internal/service/note_index_test.go` の `TestNoteService_EnqueueFailureIsLoggedNotReturned`。

## 退けた案

- **500 を返す**：書き込みは既にコミットされているので、失敗と報告するのは事実と違う。`POST` は冪等でない（ID はサーバが作る）ため、クライアントが再試行すると note が 2 つできる。
- **コミット後に失敗したら note を消す（補償）**：消す処理も失敗しうるし、その間に他のリクエストが note を読んでいる。
- **outbox**：正しいが、テーブル・送信処理・その監視が要り、サンプルの範囲を超える。派生データが欠けると困る業務（課金、通知）ではこれを入れる。ジョブを足すときに、失敗をログで済ませてよいかを必ず判断すること。

## 適用範囲

この判断は「失われても次の書き込みか手動の再実行で取り戻せる派生データ」のジョブに限る。取り戻せない副作用（メール送信など）のジョブで同じ扱いにするなら、そのジョブの service に理由を書く。
