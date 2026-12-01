package main

import (
	"flag"
	"fmt"
	"log"
)

func main() {
	createGod := flag.Bool("create-god", false, "创建服务端专用 god 账号并显示一次恢复密钥")
	flag.Parse()
	cfg := loadSettings()
	if *createGod {
		st, err := openStore(cfg.DatabasePath)
		if err != nil {
			log.Fatal(err)
		}
		defer st.Close()
		token, err := st.ProvisionGod()
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("用户名：god\n恢复密钥（仅显示一次，请保存）：%s\n", token)
		return
	}
	if err := runServer(cfg); err != nil {
		log.Fatal(err)
	}
}
