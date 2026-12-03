# 审查修复复现说明

临时数据、截图、一次性脚本统一放在仓库根目录 `tmp/`（已被忽略），不要把真实数据库、令牌或截图提交到 `scripts/`。

## 后端

```sh
cd server
GOCACHE="$PWD/../tmp/gocache" go test ./...
GOCACHE="$PWD/../tmp/gocache" go vet ./...
```

重点回归：`go test ./rental -run "Test(UserBinding|TOUNewTenant|AutoBillMonth|BillCoverage|BindAllowsMultiRole)" -v`。

## 前端

```sh
cd web
npx vue-tsc --noEmit
npx vite build --outDir ../tmp/web-dist-review --emptyOutDir
```

## 无头浏览器

使用临时端口与 `tmp/` 下的临时数据目录启动后端，前端产物指向 `tmp/web-dist-review`。通过真实点击与键盘输入覆盖：租户生成关联授权码、房东凭码关联、待审核状态展示、季付非锚点月账单展示、自动出账设置与浅色主题申请表。至少连续执行两轮，并检查 375–412px 无横向溢出、无 JavaScript 报错。
