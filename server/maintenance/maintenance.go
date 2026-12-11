// Package maintenance 提供实例层注册的全局维护闸中间件。
package maintenance

import "github.com/gin-gonic/gin"

var middlewares []gin.HandlerFunc

// Register 在进程启动期注册一个全局 API 维护闸。
func Register(handler gin.HandlerFunc) {
	middlewares = append(middlewares, handler)
}

// Middlewares 返回已注册的维护闸，供路由装配期遍历。
func Middlewares() []gin.HandlerFunc {
	return append([]gin.HandlerFunc(nil), middlewares...)
}
