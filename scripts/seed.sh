#!/usr/bin/env bash
# Seeds a local development database with demo data through the real API, so every rule
# (password hashing, tenant isolation, validation, audit log) applies exactly as in production.
#
# Requirements: the API is running (`make run`) with its log written to $SERVER_LOG and
# notification.logLinks=true (invite links are read from that log). Run once on an empty database.
#
#   go run ./cmd/server serve > /tmp/hr-api.log 2>&1 &
#   SERVER_LOG=/tmp/hr-api.log ./scripts/seed.sh
#
# DEV-ONLY demo accounts (also listed in README.md "Seed data"). Never use these anywhere real.
set -euo pipefail

API="${API:-http://localhost:8080/api/v1}"
SERVER_LOG="${SERVER_LOG:?set SERVER_LOG to the API server log file}"

PLATFORM_EMAIL="superadmin@hr.local"
PLATFORM_PASSWORD="SuperAdmin123"
COMPANY_CODE="ACME"
ADMIN_EMAIL="admin@acme.test"
TENANT_PASSWORD="Password123" # tenant admin and every invited demo user

cd "$(dirname "$0")/.."

say() { printf '\033[1m==> %s\033[0m\n' "$*"; }

# call METHOD PATH [JSON] [TOKEN] -> prints .data, fails on a non-2xx response.
call() {
  local method=$1 path=$2 body=${3:-} token=${4:-} out code
  local args=(-sS -X "$method" -H 'Content-Type: application/json' -w '\n%{http_code}')
  [[ -n $token ]] && args+=(-H "Authorization: Bearer $token")
  [[ -n $body ]] && args+=(--data "$body")
  out=$(curl "${args[@]}" "$API$path")
  code=${out##*$'\n'}
  out=${out%$'\n'*}
  if [[ $code != 2* ]]; then
    echo "FAILED $method $path ($code): $out" >&2
    exit 1
  fi
  [[ -n $out ]] && jq -c '.data' <<<"$out" || echo '{}'
}

# Dates (tenant timezone Asia/Jakarta): previous Monday through the Sunday after next.
TZ_TENANT=Asia/Jakarta
dow=$(TZ=$TZ_TENANT date +%u)
monday=$(TZ=$TZ_TENANT date -v-"$((dow - 1))"d +%F)
shift_days() { date -j -v"$2"d -f %F "$1" +%F; }
prev_monday=$(shift_days "$monday" -7)
end_next_week=$(shift_days "$monday" +13)
year=$(TZ=$TZ_TENANT date +%Y)

say "Platform super admin ($PLATFORM_EMAIL)"
printf '%s\n' "$PLATFORM_PASSWORD" |
  go run ./cmd/server platform create-user --email "$PLATFORM_EMAIL" --name "Platform Super Admin" --role super_admin
PTOKEN=$(call POST /platform/auth/login "$(jq -nc --arg e "$PLATFORM_EMAIL" --arg p "$PLATFORM_PASSWORD" '{email:$e,password:$p}')" | jq -r .accessToken)

say "Plans"
call POST /platform/plans '{"code":"STARTER","name":"Starter","description":"Small teams","maxEmployees":25,"features":["attendance","roster"]}' "$PTOKEN" >/dev/null
call POST /platform/users "$(jq -nc '{email:"finance@hr.local",fullName:"Fina Finance",role:"finance",password:"Finance12345"}')" "$PTOKEN" >/dev/null || true
BUSINESS=$(call POST /platform/plans '{"code":"BUSINESS","name":"Business","description":"Growing companies","maxEmployees":200,"features":["attendance","roster","import","documents"]}' "$PTOKEN" | jq -r .id)

say "Tenants"
signup() { # name code adminName adminEmail
  jq -nc --arg n "$1" --arg c "$2" --arg an "$3" --arg ae "$4" --arg p "$TENANT_PASSWORD" --arg plan "$BUSINESS" \
    '{companyName:$n,companyCode:$c,adminFullName:$an,adminEmail:$ae,password:$p,timezone:"Asia/Jakarta",locale:"en",industry:"Retail",planId:$plan}'
}
ACME=$(call POST /platform/tenants "$(signup 'PT Acme Indonesia' "$COMPANY_CODE" 'Andi Admin' "$ADMIN_EMAIL")" "$PTOKEN" | jq -r .tenant.id)
call POST "/platform/tenants/$ACME/status" '{"status":"active","reason":"Seed: paid customer"}' "$PTOKEN" >/dev/null
call PUT "/platform/tenants/$ACME/plan" "$(jq -nc --arg p "$BUSINESS" '{planId:$p}')" "$PTOKEN" >/dev/null
# A second, trial tenant so the SaaS Admin Portal has more than one row (and isolation is visible).
call POST /platform/tenants "$(signup 'Globex Coffee' 'GLOBEX' 'Gita Owner' 'owner@globex.test')" "$PTOKEN" >/dev/null

mlogin() { # email -> access token
  call POST /auth/login "$(jq -nc --arg c "$COMPANY_CODE" --arg e "$1" --arg p "$TENANT_PASSWORD" '{companyCode:$c,email:$e,password:$p,deviceId:"seed-device"}')" | jq -r .accessToken
}
T=$(mlogin "$ADMIN_EMAIL")

say "Master data"
dept() { call POST /departments "$(jq -nc --arg c "$1" --arg n "$2" '{code:$c,name:$n}')" "$T" | jq -r .id; }
D_OPS=$(dept OPS Operations); D_HR=$(dept HR "Human Resources"); D_WH=$(dept WH Warehouse)
pos() { call POST /positions "$(jq -nc --arg c "$1" --arg n "$2" --arg d "$3" '{code:$c,name:$n,departmentId:$d}')" "$T" | jq -r .id; }
P_MGR=$(pos OPSMGR "Operations Manager" "$D_OPS"); P_STAFF=$(pos STAFF "Store Staff" "$D_OPS")
P_HR=$(pos HRGEN "HR Generalist" "$D_HR"); P_WH=$(pos PICKER "Warehouse Picker" "$D_WH")
loc() { call POST /work-locations "$(jq -nc --arg c "$1" --arg n "$2" --arg a "$3" --argjson la "$4" --argjson lo "$5" --argjson r "$6" '{code:$c,name:$n,address:$a,latitude:$la,longitude:$lo,radiusMeters:$r}')" "$T" | jq -r .id; }
L_HQ=$(loc HQ "Jakarta HQ" "Jl. Jend. Sudirman, Jakarta Pusat" -6.2088 106.8456 150)
L_WH=$(loc WHBKS "Bekasi Warehouse" "Kawasan Industri, Bekasi" -6.2383 106.9756 250)

say "Employees"
emp() { # number name email gender dept pos loc join type [manager]
  jq -nc --arg no "$1" --arg n "$2" --arg e "$3" --arg g "$4" --arg d "$5" --arg p "$6" --arg l "$7" --arg j "$8" --arg t "$9" --arg m "${10:-}" \
    '{employeeNumber:$no,fullName:$n,email:$e,phone:"+62812000\($no[-4:])",gender:$g,birthDate:"1992-05-14",address:"Jakarta",
      emergencyContact:{name:"Family",relationship:"spouse",phone:"+62811000000"},
      departmentId:$d,positionId:$p,workLocationIds:[$l],primaryWorkLocationId:$l,joinDate:$j,employmentType:$t,status:"active"}
     + (if $m == "" then {} else {managerId:$m} end)' |
    { read -r body; call POST /employees "$body" "$T" | jq -r .id; }
}
E_HR=$(emp EMP-0001 "Hana Wijaya" hr@acme.test female "$D_HR" "$P_HR" "$L_HQ" 2022-01-10 permanent)
E_MGR=$(emp EMP-0002 "Budi Santoso" manager@acme.test male "$D_OPS" "$P_MGR" "$L_HQ" 2021-03-01 permanent)
E1=$(emp EMP-0003 "Citra Lestari" citra@acme.test female "$D_OPS" "$P_STAFF" "$L_HQ" 2023-06-15 permanent "$E_MGR")
E2=$(emp EMP-0004 "Dewi Anggraini" dewi@acme.test female "$D_OPS" "$P_STAFF" "$L_HQ" 2024-02-01 contract "$E_MGR")
E3=$(emp EMP-0005 "Eko Prasetyo" eko@acme.test male "$D_OPS" "$P_STAFF" "$L_HQ" 2024-08-19 part_time "$E_MGR")
E4=$(emp EMP-0006 "Fajar Nugroho" fajar@acme.test male "$D_WH" "$P_WH" "$L_WH" 2023-11-06 permanent "$E_MGR")
E5=$(emp EMP-0007 "Gilang Ramadhan" gilang@acme.test male "$D_WH" "$P_WH" "$L_WH" 2025-01-13 contract "$E_MGR")
E6=$(emp EMP-0008 "Intan Permata" intan@acme.test female "$D_OPS" "$P_STAFF" "$L_HQ" 2025-04-07 permanent "$E_MGR")

say "Invite and activate demo logins (HR, manager, two employees)"
invite() { # employeeId role
  call POST "/employees/$1/invite" "$(jq -nc --arg r "$2" '{role:$r}')" "$T" >/dev/null
  sleep 0.3
  local token
  token=$(grep -o 'link=[^ ]*invite[^ ]*' "$SERVER_LOG" | tail -1 | sed -E 's/.*[?&]token=([^&" ]*).*/\1/')
  [[ -n $token ]] || { echo "no invite link in $SERVER_LOG (is notification.logLinks on?)" >&2; exit 1; }
  call POST /auth/invitations/accept "$(jq -nc --arg t "$token" --arg p "$TENANT_PASSWORD" '{token:$t,password:$p,deviceId:"seed-device"}')" >/dev/null
}
invite "$E_HR" hr
invite "$E_MGR" manager
invite "$E1" employee
invite "$E4" employee

say "Shifts, holidays, template"
shift() { call POST /shifts "$(jq -nc --arg c "$1" --arg n "$2" --arg s "$3" --arg e "$4" --argjson b "$5" --arg col "$6" '{code:$c,name:$n,startTime:$s,endTime:$e,breakMinutes:$b,color:$col}')" "$T" | jq -r .id; }
S_AM=$(shift MORNING "Morning" 08:00 17:00 60 '#2563EB')
S_PM=$(shift EVENING "Evening" 14:00 22:00 30 '#F59E0B')
S_NT=$(shift NIGHT "Night" 22:00 06:00 30 '#7C3AED')
for h in "$year-12-25|Hari Raya Natal" "$((year + 1))-01-01|Tahun Baru Masehi" "$year-12-24|Cuti Bersama Natal"; do
  call POST /holidays "$(jq -nc --arg d "${h%%|*}" --arg n "${h#*|}" '{date:$d,name:$n}')" "$T" >/dev/null
done
call POST /roster-templates "$(jq -nc --arg s "$S_AM" \
  '{name:"5-2 Office week",description:"Mon-Fri morning, weekend off",cycleDays:7,
    days:[range(0;7) as $i | if $i < 5 then {dayIndex:$i,type:"shift",shiftId:$s} else {dayIndex:$i,type:"day_off"} end]}')" "$T" >/dev/null

say "Roster $prev_monday .. $end_next_week"
bulk() { # ids-json type shift weekdays-json
  call POST /roster-assignments/bulk "$(jq -nc --argjson ids "$1" --arg s "$prev_monday" --arg e "$end_next_week" --arg t "$2" --arg sh "$3" --argjson w "$4" \
    '{employeeIds:$ids,startDate:$s,endDate:$e,type:$t,weekdays:$w,overwrite:true} + (if $sh == "" then {} else {shiftId:$sh} end)')" "$T" >/dev/null
}
OFFICE=$(jq -nc --arg a "$E_HR" --arg b "$E_MGR" --arg c "$E1" --arg d "$E6" '[$a,$b,$c,$d]')
SPLIT=$(jq -nc --arg a "$E2" --arg b "$E3" '[$a,$b]')
WAREHOUSE=$(jq -nc --arg a "$E4" --arg b "$E5" '[$a,$b]')
bulk "$OFFICE" shift "$S_AM" '[1,2,3,4,5]'
bulk "$OFFICE" day_off "" '[6,7]'
bulk "$SPLIT" shift "$S_PM" '[1,2,3,4,6]'
bulk "$SPLIT" day_off "" '[5,7]'
bulk "$WAREHOUSE" shift "$S_NT" '[1,2,3,4,5]'
bulk "$WAREHOUSE" day_off "" '[6,7]'
# Publish last and this week; next week stays a draft so the portal shows both states.
call POST /roster-assignments/publish "$(jq -nc --arg s "$prev_monday" --arg e "$(shift_days "$monday" +6)" '{startDate:$s,endDate:$e}')" "$T" >/dev/null

say "Attendance today (one in range, one out of range -> pending approval)"
TC=$(mlogin citra@acme.test)
call POST /attendance/clock-in '{"latitude":-6.20885,"longitude":106.84565,"accuracyMeters":12,"deviceId":"seed-device","source":"mobile"}' "$TC" >/dev/null
TF=$(mlogin fajar@acme.test)
call POST /attendance/clock-in '{"latitude":-6.2250,"longitude":106.9000,"accuracyMeters":20,"deviceId":"seed-device","source":"mobile","reason":"Picking up stock at the supplier first"}' "$TF" >/dev/null
call POST /attendance-corrections "$(jq -nc --arg d "$(shift_days "$monday" -3)" \
  '{workDate:$d,eventType:"clock_in",requestedAt:"\($d)T01:05:00Z",reason:"Forgot to clock in, phone battery died"}')" "$TC" >/dev/null

say "Done"
cat <<EOF
SaaS Admin Portal  http://localhost:3001  $PLATFORM_EMAIL
Merchant Portal    http://localhost:3000  company $COMPANY_CODE  $ADMIN_EMAIL (tenant_admin)
                                          hr@acme.test (hr), manager@acme.test (manager)
Passwords are in scripts/seed.sh (PLATFORM_PASSWORD, TENANT_PASSWORD).
EOF
